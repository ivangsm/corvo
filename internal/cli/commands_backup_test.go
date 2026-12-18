package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBackupCommandTriggersAdminEndpoint(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/admin/backups" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer admin-token" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"invalid token","request_id":"req_1"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"filename":"corvo-20261218T120000Z.surql","bytes":1234,"timestamp":"2026-12-18T12:00:00Z"}`)
	}))
	t.Cleanup(srv.Close)

	res := runCLI(t, []string{"backup"}, "", map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "admin-token",
	})
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	var out struct {
		Filename  string `json:"filename"`
		Bytes     int64  `json:"bytes"`
		Timestamp string `json:"timestamp"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
		t.Fatalf("decode stdout JSON: %v; stdout=%q", err, res.stdout)
	}
	if out.Filename != "corvo-20261218T120000Z.surql" || out.Bytes != 1234 || out.Timestamp != "2026-12-18T12:00:00Z" {
		t.Fatalf("unexpected backup output: %+v", out)
	}
	if calls.Load() != 1 {
		t.Fatalf("request count = %d, want 1", calls.Load())
	}
}

func TestBackupCommandRequiresTokenAndSurfaces503(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"automated backups are disabled","retryable":true,"request_id":"req_2"}}`)
	}))
	t.Cleanup(srv.Close)

	missing := runCLI(t, []string{"backup"}, "", map[string]string{"CORVO_URL": srv.URL})
	if missing.code != ExitUsage {
		t.Fatalf("missing token exit = %d, want %d", missing.code, ExitUsage)
	}
	if calls.Load() != 0 {
		t.Fatalf("request was sent without token")
	}

	disabled := runCLI(t, []string{"backup"}, "", map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "admin-token",
	})
	if disabled.code != ExitRuntime {
		t.Fatalf("disabled exit = %d, want %d; stderr=%s", disabled.code, ExitRuntime, disabled.stderr)
	}
	if !strings.Contains(disabled.stderr, "disabled") {
		t.Fatalf("stderr = %q, want disabled error detail", disabled.stderr)
	}
	if calls.Load() != 1 {
		t.Fatalf("request count = %d, want 1", calls.Load())
	}
}
