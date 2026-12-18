package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
)

type auditEventResponse struct {
	ID               string `json:"id"`
	OrgID            string `json:"org_id"`
	WorkspaceID      string `json:"workspace_id"`
	ProjectID        string `json:"project_id"`
	ChainID          string `json:"chain_id"`
	ChainSeq         int    `json:"chain_seq"`
	ActorPrincipalID string `json:"actor_principal_id"`
	ActorKind        string `json:"actor_kind"`
	Action           string `json:"action"`
	ResourceType     string `json:"resource_type"`
	ResourceID       string `json:"resource_id"`
	Outcome          string `json:"outcome"`
	RequestID        string `json:"request_id"`
	TraceID          string `json:"trace_id"`
	BeforeHash       string `json:"before_hash"`
	AfterHash        string `json:"after_hash"`
	MetadataJSON     string `json:"metadata_json"`
	PreviousHash     string `json:"previous_hash"`
	Hash             string `json:"hash"`
	CreatedAt        string `json:"created_at"`
}

type auditListResponse struct {
	Events       []auditEventResponse `json:"events"`
	NextAfterSeq int                  `json:"next_after_seq"`
}

type outboxEventResponse struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Sequence    int    `json:"sequence"`
	EventType   string `json:"event_type"`
	EntityType  string `json:"entity_type"`
	EntityID    string `json:"entity_id"`
	PayloadJSON string `json:"payload_json"`
	CreatedAt   string `json:"created_at"`
}

type outboxListResponse struct {
	Events            []outboxEventResponse `json:"events"`
	NextAfterSequence int                   `json:"next_after_sequence"`
}

func TestAuditAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Audit Alpha")
	base := "/v1/projects/" + fx.Project.ID

	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":       "audit/key",
		"content":   "Audit content for project chain.",
		"rationale": "audit fixture",
	}), http.StatusCreated)
	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories/archive", fx.Token, map[string]any{
		"key":    "audit/key",
		"reason": "audit archive fixture",
	}), http.StatusOK)

	t.Run("auth required", func(t *testing.T) {
		rec := env.do(http.MethodGet, base+"/audit", nil, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		rec = env.do(http.MethodPost, base+"/audit/verify", nil, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	})

	var all auditListResponse
	t.Run("list ordered project chain events with full fields", func(t *testing.T) {
		rec := env.doWithToken(http.MethodGet, base+"/audit", fx.Token, nil)
		all = decodeBodyAt[auditListResponse](t, rec, http.StatusOK)
		if len(all.Events) < 3 {
			t.Fatalf("audit events = %d, want at least 3: %+v", len(all.Events), all.Events)
		}
		if all.NextAfterSeq != all.Events[len(all.Events)-1].ChainSeq {
			t.Fatalf("next_after_seq = %d, want last chain_seq %d", all.NextAfterSeq, all.Events[len(all.Events)-1].ChainSeq)
		}
		actions := map[string]bool{}
		for i, ev := range all.Events {
			if ev.ChainSeq != i+1 {
				t.Fatalf("event %d chain_seq = %d, want %d", i, ev.ChainSeq, i+1)
			}
			if ev.ID == "" || ev.OrgID != fx.Org.ID || ev.WorkspaceID != fx.Workspace.ID ||
				ev.ProjectID != fx.Project.ID || ev.ChainID != "project:"+fx.Project.ID ||
				ev.ActorPrincipalID != fx.Owner.ID || ev.ActorKind != "human" ||
				ev.Action == "" || ev.ResourceType == "" || ev.ResourceID == "" ||
				ev.Outcome != "success" || ev.RequestID == "" || ev.Hash == "" ||
				ev.PreviousHash == "" || ev.CreatedAt == "" {
				t.Fatalf("audit event %d has missing/invalid fields: %+v", i, ev)
			}
			if len(ev.Hash) != 64 || len(ev.PreviousHash) != 64 {
				t.Fatalf("event %d hash lengths = %d/%d, want 64/64", i, len(ev.Hash), len(ev.PreviousHash))
			}
			if !json.Valid([]byte(ev.MetadataJSON)) {
				t.Fatalf("event %d metadata_json is not valid JSON: %q", i, ev.MetadataJSON)
			}
			actions[ev.Action] = true
		}
		if !actions["project.create"] || !actions["memory.store"] || !actions["memory.archive"] {
			t.Fatalf("audit actions = %v, want project/memory mutations", actions)
		}
		if actions["workspace.create"] || actions["organization.bootstrap"] {
			t.Fatalf("project audit list leaked non-project chain events: %v", actions)
		}
	})

	t.Run("cursor pagination without gaps or duplicates", func(t *testing.T) {
		seen := map[int]bool{}
		cursor := 0
		var collected []int
		for i := 0; i < 20; i++ {
			rec := env.doWithToken(http.MethodGet,
				fmt.Sprintf("%s/audit?limit=2&after_seq=%d", base, cursor), fx.Token, nil)
			page := decodeBodyAt[auditListResponse](t, rec, http.StatusOK)
			if page.Events == nil {
				t.Fatalf("page events is nil, want non-nil slice")
			}
			if len(page.Events) == 0 {
				if page.NextAfterSeq != cursor {
					t.Fatalf("empty page next_after_seq = %d, want cursor %d", page.NextAfterSeq, cursor)
				}
				break
			}
			if len(page.Events) > 2 {
				t.Fatalf("page events = %d, want <= 2", len(page.Events))
			}
			for _, ev := range page.Events {
				if ev.ChainSeq <= cursor || seen[ev.ChainSeq] {
					t.Fatalf("unexpected chain_seq %d after cursor %d (seen=%v)", ev.ChainSeq, cursor, seen)
				}
				seen[ev.ChainSeq] = true
				collected = append(collected, ev.ChainSeq)
				cursor = ev.ChainSeq
			}
			if page.NextAfterSeq != cursor {
				t.Fatalf("next_after_seq = %d, want %d", page.NextAfterSeq, cursor)
			}
		}
		if len(collected) != len(all.Events) {
			t.Fatalf("paginated events = %v, want %d events", collected, len(all.Events))
		}
		for i, seq := range collected {
			if seq != i+1 {
				t.Fatalf("paginated sequences = %v, want contiguous from 1", collected)
			}
		}

		rec := env.doWithToken(http.MethodGet, base+"/audit?after_seq=999999", fx.Token, nil)
		emptyRec := decodeBodyAt[auditListResponse](t, rec, http.StatusOK)
		if emptyRec.Events == nil || len(emptyRec.Events) != 0 || emptyRec.NextAfterSeq != 999999 {
			t.Fatalf("empty audit page = %+v", emptyRec)
		}
		if !strings.Contains(rec.Body.String(), `"events":[]`) {
			t.Fatalf("empty audit page should serialize events as []: %s", rec.Body.String())
		}
	})

	t.Run("invalid query parameters rejected", func(t *testing.T) {
		for _, query := range []string{
			"limit=0",
			"limit=-1",
			"limit=201",
			"limit=abc",
			"after_seq=-1",
			"after_seq=abc",
		} {
			rec := env.doWithToken(http.MethodGet, base+"/audit?"+query, fx.Token, nil)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		}
	})

	t.Run("verify valid chain and cross org denial", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, base+"/audit/verify", fx.Token, nil)
		verified := decodeBodyAt[struct {
			Verified bool   `json:"verified"`
			ChainID  string `json:"chain_id"`
		}](t, rec, http.StatusOK)
		if !verified.Verified || verified.ChainID != "project:"+fx.Project.ID {
			t.Fatalf("verify response = %+v", verified)
		}
		// Read and verify endpoints must not append audit events.
		afterRec := env.doWithToken(http.MethodGet, base+"/audit", fx.Token, nil)
		after := decodeBodyAt[auditListResponse](t, afterRec, http.StatusOK)
		if len(after.Events) != len(all.Events) {
			t.Fatalf("audit event count changed after read/verify: %d -> %d", len(all.Events), len(after.Events))
		}

		fxB := env.newProjectFixture("Audit Beta")
		rec = env.doWithToken(http.MethodGet, base+"/audit", fxB.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
		rec = env.doWithToken(http.MethodPost, base+"/audit/verify", fxB.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("tampered audit event fails verification with conflict", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := env.store.Exec(ctx,
			`UPDATE audit_event SET metadata_json = $metadata_json WHERE record::id(id) = $id;`,
			map[string]any{
				"id":            all.Events[1].ID,
				"metadata_json": `{"tampered":true}`,
			}); err != nil {
			t.Fatalf("tamper audit event: %v", err)
		}
		rec := env.doWithToken(http.MethodPost, base+"/audit/verify", fx.Token, nil)
		payload := assertError(t, rec, http.StatusConflict, "conflict", "")
		if payload.Message != "audit chain verification failed" {
			t.Fatalf("verify failure message = %q", payload.Message)
		}
		if payload.Retryable {
			t.Fatalf("verify failure retryable = true, want false")
		}
		if strings.Contains(strings.ToLower(rec.Body.String()), "select ") {
			t.Fatalf("verify failure leaked raw query text: %s", rec.Body.String())
		}
		reason, _ := payload.Details["reason"].(string)
		if reason == "" || !strings.Contains(reason, "audit chain") {
			t.Fatalf("verify failure details reason = %q, details=%v", reason, payload.Details)
		}
	})

	t.Run("nil store fails closed", func(t *testing.T) {
		nilEnv := newTestEnv(t, func(opts *api.Options) { opts.Store = nil })
		nilFx := nilEnv.newProjectFixture("Audit Nil Store")
		nilBase := "/v1/projects/" + nilFx.Project.ID
		for _, tc := range []struct {
			method string
			target string
		}{
			{http.MethodGet, nilBase + "/audit"},
			{http.MethodPost, nilBase + "/audit/verify"},
			{http.MethodGet, "/v1/outbox"},
		} {
			rec := nilEnv.doWithToken(tc.method, tc.target, nilFx.Token, nil)
			assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
		}
	})
}

func TestOutboxAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Outbox Alpha")
	base := "/v1/projects/" + fx.Project.ID

	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":       "outbox/key",
		"content":   "Outbox event content.",
		"rationale": "outbox fixture",
	}), http.StatusCreated)

	t.Run("auth required", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/outbox", nil, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("sequences and cursor pagination", func(t *testing.T) {
		cursor := 0
		var collected []outboxEventResponse
		for i := 0; i < 20; i++ {
			rec := env.doWithToken(http.MethodGet,
				fmt.Sprintf("/v1/outbox?limit=2&after_sequence=%d", cursor), fx.Token, nil)
			page := decodeBodyAt[outboxListResponse](t, rec, http.StatusOK)
			if rec.Header().Get("X-Request-ID") == "" {
				t.Fatalf("missing X-Request-ID header")
			}
			if page.Events == nil {
				t.Fatalf("outbox events is nil, want non-nil slice")
			}
			if len(page.Events) == 0 {
				if page.NextAfterSequence != cursor {
					t.Fatalf("empty page next_after_sequence = %d, want cursor %d", page.NextAfterSequence, cursor)
				}
				break
			}
			if len(page.Events) > 2 {
				t.Fatalf("page events = %d, want <= 2", len(page.Events))
			}
			for _, ev := range page.Events {
				if ev.Sequence <= cursor {
					t.Fatalf("sequence %d not > cursor %d", ev.Sequence, cursor)
				}
				if ev.ID == "" || ev.OrgID != fx.Org.ID || ev.EventType == "" ||
					ev.EntityType == "" || ev.EntityID == "" || ev.CreatedAt == "" ||
					!json.Valid([]byte(ev.PayloadJSON)) {
					t.Fatalf("outbox event has missing/invalid fields: %+v", ev)
				}
				cursor = ev.Sequence
				collected = append(collected, ev)
			}
			if page.NextAfterSequence != cursor {
				t.Fatalf("next_after_sequence = %d, want %d", page.NextAfterSequence, cursor)
			}
		}
		if len(collected) != 4 {
			t.Fatalf("outbox events = %d, want 4: %+v", len(collected), collected)
		}
		eventTypes := map[string]bool{}
		for i, ev := range collected {
			if ev.Sequence != i+1 {
				t.Fatalf("outbox sequences = %d at position %d, want contiguous from 1", ev.Sequence, i)
			}
			eventTypes[ev.EventType] = true
		}
		for _, want := range []string{"organization.bootstrap", "workspace.created", "project.created", "memory.stored"} {
			if !eventTypes[want] {
				t.Fatalf("outbox event types = %v, missing %s", eventTypes, want)
			}
		}

		rec := env.doWithToken(http.MethodGet, "/v1/outbox?after_sequence=999999", fx.Token, nil)
		emptyRec := decodeBodyAt[outboxListResponse](t, rec, http.StatusOK)
		if emptyRec.Events == nil || len(emptyRec.Events) != 0 || emptyRec.NextAfterSequence != 999999 {
			t.Fatalf("empty outbox page = %+v", emptyRec)
		}
		if !strings.Contains(rec.Body.String(), `"events":[]`) {
			t.Fatalf("empty outbox page should serialize events as []: %s", rec.Body.String())
		}
	})

	t.Run("project filter and invalid parameters", func(t *testing.T) {
		rec := env.doWithToken(http.MethodGet, "/v1/outbox?project_id="+fx.Project.ID, fx.Token, nil)
		filtered := decodeBodyAt[outboxListResponse](t, rec, http.StatusOK)
		if len(filtered.Events) != 2 {
			t.Fatalf("project outbox events = %d, want 2: %+v", len(filtered.Events), filtered.Events)
		}
		for _, ev := range filtered.Events {
			if ev.ProjectID != fx.Project.ID {
				t.Fatalf("project filter returned event from project %q: %+v", ev.ProjectID, ev)
			}
		}

		for _, query := range []string{
			"limit=0",
			"limit=-1",
			"limit=201",
			"limit=abc",
			"after_sequence=-1",
			"after_sequence=abc",
		} {
			rec := env.doWithToken(http.MethodGet, "/v1/outbox?"+query, fx.Token, nil)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		}
		rec = env.doWithToken(http.MethodGet, "/v1/outbox?project_id=prj_00000000000000000000000000000000", fx.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("cross org isolation", func(t *testing.T) {
		fxB := env.newProjectFixture("Outbox Beta")
		recA := env.doWithToken(http.MethodGet, "/v1/outbox?limit=200", fx.Token, nil)
		eventsA := decodeBodyAt[outboxListResponse](t, recA, http.StatusOK).Events
		idsA := map[string]bool{}
		for _, ev := range eventsA {
			if ev.OrgID != fx.Org.ID {
				t.Fatalf("org A outbox leaked event %+v", ev)
			}
			idsA[ev.ID] = true
		}
		recB := env.doWithToken(http.MethodGet, "/v1/outbox?limit=200", fxB.Token, nil)
		eventsB := decodeBodyAt[outboxListResponse](t, recB, http.StatusOK).Events
		if len(eventsB) == 0 {
			t.Fatalf("org B outbox is empty")
		}
		foundBProject := false
		for _, ev := range eventsB {
			if ev.OrgID != fxB.Org.ID {
				t.Fatalf("org B outbox leaked event %+v", ev)
			}
			if idsA[ev.ID] {
				t.Fatalf("org B outbox returned org A event %+v", ev)
			}
			if ev.EntityID == fxB.Project.ID {
				foundBProject = true
			}
		}
		if !foundBProject {
			t.Fatalf("org B outbox missing project event: %+v", eventsB)
		}

		rec := env.doWithToken(http.MethodGet, "/v1/outbox?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})
}
