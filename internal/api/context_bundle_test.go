package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/retrieval"
)

func TestContextBundleAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Context Bundle Alpha")
	base := "/v1/projects/" + fx.Project.ID

	t.Run("auth and request validation", func(t *testing.T) {
		rec := env.do(http.MethodPost, base+"/context-bundle", nil, map[string]any{})
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")

		cases := []struct {
			name string
			body any
		}{
			{"negative budget", map[string]any{"budget_tokens": -1}},
			{"negative snippets", map[string]any{"max_memory_snippets": -1}},
			{"invalid response format", map[string]any{"response_format": "brief"}},
			{"unknown field", []byte(`{"query":"x","org_id":"org_injected"}`)},
			{"malformed", []byte(`{"query":`)},
			{"trailing", []byte(`{"query":"a"}{"query":"b"}`)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, tc.body)
				assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
			})
		}
	})

	instruction := decodeBodyAt[instructions.Instruction](t,
		env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
			"scope":      "project",
			"project_id": fx.Project.ID,
			"title":      "Bundle instruction",
			"body":       "Always include a concise test plan in context bundles.",
			"priority":   "high",
		}), http.StatusCreated)

	lesson := decodeBodyAt[learning.Lesson](t,
		env.doWithToken(http.MethodPost, base+"/lessons", fx.Token, map[string]any{
			"title":     "Verify context budget",
			"rule":      "Keep citations within the requested token budget.",
			"condition": "when composing context bundles",
			"evidence":  []string{"capture:context-bundle-test"},
		}), http.StatusCreated)
	_, reviewerToken := env.createHumanTokenWithRole(fx.Token, "Context Bundle Reviewer", "admin")
	activeLesson := decodeBodyAt[learning.Lesson](t,
		env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", reviewerToken, map[string]any{
			"decision": "approve",
			"note":     "reviewed for context bundle test",
		}), http.StatusOK)
	if activeLesson.Status != "active" {
		t.Fatalf("lesson status = %q, want active", activeLesson.Status)
	}

	memoryKey := "context/deploy"
	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":       memoryKey,
		"content":   "Deploy canary releases for payments service using context bundles.",
		"rationale": "context bundle retrieval fixture",
	}), http.StatusCreated)
	indexed := decodeBodyAt[retrieval.IndexResult](t,
		env.doWithToken(http.MethodPost, base+"/memories/index", fx.Token, map[string]any{"key": memoryKey}),
		http.StatusOK)
	if indexed.MemoryKey != memoryKey || len(indexed.Chunks) == 0 || !indexed.Degraded {
		t.Fatalf("index result = %+v", indexed)
	}

	t.Run("bundle contains instructions lessons and citations within budget", func(t *testing.T) {
		rec := env.do(http.MethodPost, base+"/context-bundle", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-context-bundle-1",
		}, map[string]any{
			"query":               "canary",
			"budget_tokens":       500,
			"max_memory_snippets": 2,
		})
		bundle := decodeBodyAt[contextpack.Bundle](t, rec, http.StatusOK)
		if rec.Header().Get("X-Request-ID") != "req-context-bundle-1" {
			t.Fatalf("X-Request-ID = %q, want req-context-bundle-1", rec.Header().Get("X-Request-ID"))
		}
		if bundle.BudgetTokens != 500 || bundle.UsedTokens > 500 {
			t.Fatalf("bundle budget = %d used = %d, want budget 500 and used <= 500", bundle.BudgetTokens, bundle.UsedTokens)
		}
		if len(bundle.Instructions) != 1 || bundle.Instructions[0].Instruction.ID != instruction.ID {
			t.Fatalf("bundle instructions = %+v, want instruction %s", bundle.Instructions, instruction.ID)
		}
		if len(bundle.Lessons) != 1 || bundle.Lessons[0].ID != lesson.ID {
			t.Fatalf("bundle lessons = %+v, want lesson %s", bundle.Lessons, lesson.ID)
		}
		if len(bundle.Citations) == 0 || bundle.Citations[0].MemoryKey != memoryKey {
			t.Fatalf("bundle citations = %+v, want memory %s", bundle.Citations, memoryKey)
		}
		if !strings.Contains(rec.Body.String(), `"instructions":`) ||
			!strings.Contains(rec.Body.String(), `"lessons":`) ||
			!strings.Contains(rec.Body.String(), `"citations":`) ||
			!strings.Contains(rec.Body.String(), `"payload_tokens_estimate":`) {
			t.Fatalf("bundle response missing expected fields: %s", rec.Body.String())
		}
	})

	t.Run("compact response reduces payload and preserves budget semantics", func(t *testing.T) {
		request := map[string]any{
			"query":               "canary",
			"budget_tokens":       500,
			"max_memory_snippets": 2,
		}
		fullRec := env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, request)
		if fullRec.Code != http.StatusOK {
			t.Fatalf("full status = %d, body=%s", fullRec.Code, fullRec.Body.String())
		}
		compactRec := env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, map[string]any{
			"query":               "canary",
			"budget_tokens":       500,
			"max_memory_snippets": 2,
			"response_format":     "compact",
		})
		if compactRec.Code != http.StatusOK {
			t.Fatalf("compact status = %d, body=%s", compactRec.Code, compactRec.Body.String())
		}
		fullRaw := fullRec.Body.Bytes()
		compactRaw := compactRec.Body.Bytes()
		if len(compactRaw) > len(fullRaw)*60/100 {
			t.Fatalf("compact response = %d bytes, want <= 60%% of full %d bytes", len(compactRaw), len(fullRaw))
		}
		t.Logf("API context payload bytes: full=%d compact=%d reduction=%.1f%%", len(fullRaw), len(compactRaw), 100*(1-float64(len(compactRaw))/float64(len(fullRaw))))

		decode := func(raw []byte) map[string]any {
			t.Helper()
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("unmarshal response: %v; body=%s", err, raw)
			}
			return doc
		}
		estimateWithoutField := func(doc map[string]any) int {
			t.Helper()
			copied := make(map[string]any, len(doc))
			for key, value := range doc {
				if key != "payload_tokens_estimate" {
					copied[key] = value
				}
			}
			raw, err := json.Marshal(copied)
			if err != nil {
				t.Fatalf("marshal without estimate: %v", err)
			}
			return contextpack.EstimateTokens(string(raw))
		}
		fullDoc := decode(fullRaw)
		compactDoc := decode(compactRaw)

		for name, doc := range map[string]map[string]any{"full": fullDoc, "compact": compactDoc} {
			estimate, ok := doc["payload_tokens_estimate"].(float64)
			if !ok {
				t.Fatalf("%s payload_tokens_estimate missing: %v", name, doc)
			}
			if int(estimate) != estimateWithoutField(doc) {
				t.Fatalf("%s payload_tokens_estimate = %v, want %d", name, estimate, estimateWithoutField(doc))
			}
			used, ok := doc["used_tokens"].(float64)
			if !ok || estimate <= used {
				t.Fatalf("%s payload_tokens_estimate = %v, want > used_tokens %v", name, estimate, doc["used_tokens"])
			}
		}
		for _, key := range []string{
			"used_tokens", "budget_tokens", "omitted_instructions", "omitted_lessons",
			"omitted_citations", "truncated", "degraded", "warnings",
		} {
			if got, want := compactDoc[key], fullDoc[key]; !reflect.DeepEqual(got, want) {
				t.Errorf("compact %s = %v, want %v", key, got, want)
			}
		}
		for _, key := range []string{"instructions", "lessons", "citations"} {
			if _, ok := compactDoc[key].([]any); !ok {
				t.Errorf("compact %s = %T, want JSON array", key, compactDoc[key])
			}
		}
		compactCitation := compactDoc["citations"].([]any)[0].(map[string]any)
		for _, key := range []string{"memory_id", "memory_key", "chunk_index", "snippet", "score"} {
			if _, ok := compactCitation[key]; !ok {
				t.Errorf("compact citation missing key %q: %v", key, compactCitation)
			}
		}
		for _, forbidden := range []string{"chunk_id", "revision_hash", "revision_seq", "text"} {
			if _, ok := compactCitation[forbidden]; ok {
				t.Errorf("compact citation must omit %q: %v", forbidden, compactCitation)
			}
		}
		compactInstruction := compactDoc["instructions"].([]any)[0].(map[string]any)
		for _, key := range []string{"id", "title", "body", "priority", "status", "precedence_rank"} {
			if _, ok := compactInstruction[key]; !ok {
				t.Errorf("compact instruction missing key %q: %v", key, compactInstruction)
			}
		}
		if _, ok := compactInstruction["org_id"]; ok {
			t.Errorf("compact instruction must omit org_id: %v", compactInstruction)
		}
		compactLesson := compactDoc["lessons"].([]any)[0].(map[string]any)
		for _, key := range []string{"id", "title", "rule", "condition", "status"} {
			if _, ok := compactLesson[key]; !ok {
				t.Errorf("compact lesson missing key %q: %v", key, compactLesson)
			}
		}
		if _, ok := compactLesson["evidence_json"]; ok {
			t.Errorf("compact lesson must omit evidence_json: %v", compactLesson)
		}
	})

	t.Run("omitted budget uses defaults and tiny budget truncates", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, map[string]any{"query": "canary"})
		bundle := decodeBodyAt[contextpack.Bundle](t, rec, http.StatusOK)
		if bundle.BudgetTokens != contextpack.DefaultTotalTokens {
			t.Fatalf("default budget_tokens = %d, want %d", bundle.BudgetTokens, contextpack.DefaultTotalTokens)
		}
		if len(bundle.Instructions) != 1 || len(bundle.Lessons) != 1 || len(bundle.Citations) == 0 {
			t.Fatalf("default bundle missing content: %+v", bundle)
		}

		rec = env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, map[string]any{
			"query":         "canary",
			"budget_tokens": 1,
		})
		tiny := decodeBodyAt[contextpack.Bundle](t, rec, http.StatusOK)
		if tiny.BudgetTokens != 1 || tiny.UsedTokens > 1 || !tiny.Truncated ||
			len(tiny.Instructions) != 0 || tiny.OmittedInstructions == 0 {
			t.Fatalf("tiny bundle = %+v", tiny)
		}
	})

	t.Run("exact budget exhaustion returns valid truncated bundle without retriever error", func(t *testing.T) {
		budget := contextpack.EstimateTokens(instruction.Title) +
			contextpack.EstimateTokens(instruction.Body) +
			contextpack.EstimateTokens(activeLesson.Title) +
			contextpack.EstimateTokens(activeLesson.Rule) +
			contextpack.EstimateTokens(activeLesson.Condition)
		rec := env.doWithToken(http.MethodPost, base+"/context-bundle", fx.Token, map[string]any{
			"query":         "canary",
			"budget_tokens": budget,
		})
		bundle := decodeBodyAt[contextpack.Bundle](t, rec, http.StatusOK)
		if bundle.UsedTokens > bundle.BudgetTokens || bundle.UsedTokens != budget {
			t.Fatalf("bundle tokens used=%d budget=%d want used<=budget and used=%d", bundle.UsedTokens, bundle.BudgetTokens, budget)
		}
		if len(bundle.Citations) != 0 || !bundle.Truncated || len(bundle.Warnings) == 0 {
			t.Fatalf("exhausted bundle = %+v, want no citations, truncated=true, warnings", bundle)
		}
	})

	t.Run("cross org and unknown project denied", func(t *testing.T) {
		fxB := env.newProjectFixture("Context Bundle Beta")
		rec := env.doWithToken(http.MethodPost, base+"/context-bundle", fxB.Token, map[string]any{"query": "canary"})
		assertError(t, rec, http.StatusNotFound, "not_found", "")

		rec = env.doWithToken(http.MethodPost, "/v1/projects/prj_00000000000000000000000000000000/context-bundle",
			fx.Token, map[string]any{"query": "canary"})
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("nil context service fails closed", func(t *testing.T) {
		nilEnv := newTestEnv(t, func(opts *api.Options) { opts.Context = nil })
		nilFx := nilEnv.newProjectFixture("Context Bundle Nil")
		rec := nilEnv.doWithToken(http.MethodPost, "/v1/projects/"+nilFx.Project.ID+"/context-bundle",
			nilFx.Token, map[string]any{"query": "canary"})
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	})
}
