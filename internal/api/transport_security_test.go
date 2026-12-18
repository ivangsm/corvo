package api_test

import (
	"net/http"
	"testing"
)

func TestAPIDefensiveHeadersAndTraceparent(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Transport Security")

	meRec := env.do(http.MethodGet, "/v1/me", map[string]string{
		"Authorization": "Bearer " + fx.Token,
		"X-Request-ID":  "req-transport-headers",
		"traceparent":   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}, nil)
	assertStatus(t, meRec, http.StatusOK)
	if got := meRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := meRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := meRec.Header().Get("X-Request-ID"); got != "req-transport-headers" {
		t.Fatalf("X-Request-ID = %q, want req-transport-headers", got)
	}

	validRec := env.do(http.MethodPost, "/v1/instructions", map[string]string{
		"Authorization": "Bearer " + fx.Token,
		"X-Request-ID":  "req-trace-valid",
		"traceparent":   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}, map[string]any{"scope": "org", "title": "Trace valid", "body": "trace body"})
	assertStatus(t, validRec, http.StatusCreated)

	invalidRec := env.do(http.MethodPost, "/v1/instructions", map[string]string{
		"Authorization": "Bearer " + fx.Token,
		"X-Request-ID":  "req-trace-invalid",
		"traceparent":   "not-a-valid-traceparent",
	}, map[string]any{"scope": "org", "title": "Trace invalid", "body": "trace body"})
	assertStatus(t, invalidRec, http.StatusCreated)
	if got := invalidRec.Header().Get("X-Request-ID"); got != "req-trace-invalid" {
		t.Fatalf("invalid traceparent changed X-Request-ID to %q", got)
	}

	validRows := env.queryRows(`SELECT trace_id, request_id FROM audit_event WHERE request_id = $request_id;`,
		map[string]any{"request_id": "req-trace-valid"})
	if len(validRows) != 1 {
		t.Fatalf("valid trace audit rows = %d, want 1", len(validRows))
	}
	if got := validRows[0]["trace_id"]; got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("trace_id = %v, want W3C trace id", got)
	}
	if got := validRows[0]["request_id"]; got != "req-trace-valid" {
		t.Fatalf("request_id = %v, want req-trace-valid", got)
	}

	invalidRows := env.queryRows(`SELECT trace_id, request_id FROM audit_event WHERE request_id = $request_id;`,
		map[string]any{"request_id": "req-trace-invalid"})
	if len(invalidRows) != 1 {
		t.Fatalf("invalid trace audit rows = %d, want 1", len(invalidRows))
	}
	if got := invalidRows[0]["trace_id"]; got != nil && got != "" {
		t.Fatalf("invalid traceparent stored trace_id = %v, want empty", got)
	}
}
