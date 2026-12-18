package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/api"
)

func TestNilDomainServicesFailClosed(t *testing.T) {
	env := newTestEnv(t, func(opts *api.Options) {
		opts.Memory = nil
		opts.Retrieval = nil
		opts.Work = nil
		opts.Instructions = nil
		opts.Governance = nil
		opts.Learning = nil
		opts.Context = nil
		opts.Store = nil
	})
	fx := env.newProjectFixture("Nil Services")
	base := "/v1/projects/" + fx.Project.ID

	cases := []struct {
		method string
		target string
		body   any
	}{
		{http.MethodPost, base + "/memories", map[string]any{}},
		{http.MethodGet, base + "/memories", nil},
		{http.MethodGet, base + "/memories/by-key?key=k", nil},
		{http.MethodGet, base + "/memories/history?key=k", nil},
		{http.MethodPost, base + "/memories/archive", map[string]any{}},
		{http.MethodPost, base + "/memories/restore", map[string]any{}},
		{http.MethodPost, base + "/memories/index", map[string]any{}},
		{http.MethodPost, base + "/graph/edges", map[string]any{}},
		{http.MethodDelete, base + "/graph/edges/edg_x", nil},
		{http.MethodGet, base + "/graph/traverse?kind=k&ref=r&depth=1&direction=out", nil},
		{http.MethodPost, base + "/search", map[string]any{}},
		{http.MethodPost, base + "/context", map[string]any{}},
		{http.MethodPut, base + "/workflow", map[string]any{}},
		{http.MethodGet, base + "/workflow", nil},
		{http.MethodPost, base + "/tasks", map[string]any{}},
		{http.MethodGet, base + "/tasks", nil},
		{http.MethodGet, base + "/tasks/tsk_x", nil},
		{http.MethodPost, base + "/tasks/claim", map[string]any{}},
		{http.MethodPost, base + "/tasks/tsk_x/lease/renew", map[string]any{}},
		{http.MethodPost, base + "/tasks/tsk_x/transition", map[string]any{}},
		{http.MethodPost, base + "/tasks/tsk_x/handoffs", map[string]any{}},
		{http.MethodPost, base + "/time-entries", map[string]any{}},
		{http.MethodPost, base + "/timers/start", map[string]any{}},
		{http.MethodPost, base + "/timers/entry_x/stop", nil},
		{http.MethodGet, base + "/stats", nil},
		{http.MethodPost, base + "/context-bundle", map[string]any{}},
		{http.MethodGet, base + "/audit", nil},
		{http.MethodPost, base + "/audit/verify", nil},
		{http.MethodGet, "/v1/outbox", nil},
		{http.MethodPost, "/v1/instructions", map[string]any{}},
		{http.MethodPut, "/v1/instructions/ins_x", map[string]any{}},
		{http.MethodGet, "/v1/instructions/effective", nil},
		{http.MethodPost, "/v1/instructions/ins_x/ack", nil},
		{http.MethodPost, "/v1/conflicts", map[string]any{}},
		{http.MethodPost, "/v1/conflicts/cnf_x/resolve", map[string]any{}},
		{http.MethodGet, "/v1/conflicts", nil},
		{http.MethodPost, "/v1/confirmations", map[string]any{}},
		{http.MethodPost, "/v1/confirmations/cfm_x/decision", map[string]any{}},
		{http.MethodPost, "/v1/confirmations/cfm_x/review", map[string]any{}},
		{http.MethodGet, "/v1/confirmations/review-queue", nil},
		{http.MethodPost, base + "/captures", map[string]any{}},
		{http.MethodGet, base + "/captures", nil},
		{http.MethodPost, base + "/feedback", map[string]any{}},
		{http.MethodPost, base + "/mistakes", map[string]any{}},
		{http.MethodPatch, "/v1/mistakes/mst_x/status", map[string]any{}},
		{http.MethodPost, base + "/lessons", map[string]any{}},
		{http.MethodPost, "/v1/lessons/lsn_x/review", map[string]any{}},
		{http.MethodGet, "/v1/lessons/active", nil},
		{http.MethodPost, "/v1/lessons/lsn_x/retire", map[string]any{}},
	}
	for _, tc := range cases {
		rec := env.doWithToken(tc.method, tc.target, fx.Token, tc.body)
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	}
}

func TestNewRoutesStrictJSONRoutingAndRequestIDs(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("HTTP Behaviors")
	base := "/v1/projects/" + fx.Project.ID

	t.Run("strict JSON validation", func(t *testing.T) {
		cases := []struct {
			method  string
			target  string
			token   string
			headers map[string]string
			body    any
		}{
			{http.MethodPost, base + "/memories", fx.Token, map[string]string{"X-Request-ID": "req-new-unknown"}, map[string]any{
				"key": "k", "content": "c", "rationale": "r", "org_id": "org_injected",
			}},
			{http.MethodPost, base + "/tasks", fx.Token, nil, []byte(`{"title":`)},
			{http.MethodPost, "/v1/instructions", fx.Token, nil, []byte(`{"scope":"org","title":"t","body":"b"}{"extra":true}`)},
			{http.MethodPost, base + "/search", fx.Token, nil, map[string]any{"query": 123}},
			{http.MethodGet, base + "/tasks", "", map[string]string{"X-Request-ID": "req-new-auth"}, nil},
		}
		for _, tc := range cases {
			var rec = env.do(tc.method, tc.target, func() map[string]string {
				headers := map[string]string{}
				if tc.token != "" {
					headers["Authorization"] = "Bearer " + tc.token
				}
				for k, v := range tc.headers {
					headers[k] = v
				}
				return headers
			}(), tc.body)
			wantStatus := http.StatusBadRequest
			wantCode := "invalid_argument"
			if tc.token == "" {
				wantStatus = http.StatusUnauthorized
				wantCode = "unauthenticated"
			}
			assertError(t, rec, wantStatus, wantCode, tc.headers["X-Request-ID"])
		}
		unknownRec := env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
			"key": "k", "content": "c", "rationale": "r", "org_id": "org_injected",
		})
		payload := assertError(t, unknownRec, http.StatusBadRequest, "invalid_argument", "")
		if !strings.Contains(payload.Message, "unknown field") {
			t.Fatalf("unknown field message = %q", payload.Message)
		}
	})

	t.Run("request id preserved on new mutation", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/instructions", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-new-instruction",
		}, map[string]any{
			"scope": "org", "title": "Request id rule", "body": "Keep request ids.",
		})
		assertStatus(t, rec, http.StatusCreated)
		if rec.Header().Get("X-Request-ID") != "req-new-instruction" {
			t.Fatalf("response X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		if ids := env.auditRequestIDs("instruction.create"); !containsString(ids, "req-new-instruction") {
			t.Fatalf("instruction.create audit request ids = %v, want req-new-instruction", ids)
		}
	})

	t.Run("404 and 405 remain JSON envelopes", func(t *testing.T) {
		rec := env.do(http.MethodDelete, base+"/stats", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-new-405",
		}, nil)
		payload := assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "req-new-405")
		if payload.RequestID != "req-new-405" {
			t.Fatalf("405 request id = %q", payload.RequestID)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}

		rec = env.do(http.MethodGet, base+"/does-not-exist", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-new-404",
		}, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "req-new-404")
	})
}
