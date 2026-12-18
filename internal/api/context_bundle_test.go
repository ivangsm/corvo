package api_test

import (
	"net/http"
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
			!strings.Contains(rec.Body.String(), `"citations":`) {
			t.Fatalf("bundle response missing expected fields: %s", rec.Body.String())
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
