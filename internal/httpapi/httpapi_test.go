package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/id"
)

type envelope struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details"`
	Retryable bool           `json:"retryable"`
	RequestID string         `json:"request_id"`
}

type pingerFunc func(ctx context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

func serve(h http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) envelope {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != ContentTypeJSON {
		t.Fatalf("Content-Type = %q, want %q", ct, ContentTypeJSON)
	}
	var env envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v; body=%q", err, rec.Body.String())
	}
	return env
}

func TestHealthzLivenessWithoutPinger(t *testing.T) {
	var calls atomic.Int32
	h := New(Options{
		Pinger: pingerFunc(func(context.Context) error {
			calls.Add(1)
			return errors.New("must not be called")
		}),
	})
	rec := serve(h, http.MethodGet, "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != ContentTypeJSON {
		t.Fatalf("Content-Type = %q, want %q", ct, ContentTypeJSON)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("status body = %q, want ok", body["status"])
	}
	if calls.Load() != 0 {
		t.Fatalf("healthz called pinger %d times", calls.Load())
	}
	if rid := rec.Header().Get(HeaderRequestID); rid == "" {
		t.Fatalf("missing %s header", HeaderRequestID)
	}
}

func TestReadyz(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		var gotDeadline bool
		h := New(Options{
			Pinger: pingerFunc(func(ctx context.Context) error {
				_, gotDeadline = ctx.Deadline()
				return nil
			}),
			ReadinessTimeout: 50 * time.Millisecond,
		})
		rec := serve(h, http.MethodGet, "/readyz", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != ContentTypeJSON {
			t.Fatalf("Content-Type = %q", ct)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body["status"] != "ready" {
			t.Fatalf("status body = %q, want ready", body["status"])
		}
		if !gotDeadline {
			t.Fatalf("pinger context had no deadline")
		}
	})

	t.Run("pinger error hides cause", func(t *testing.T) {
		const secret = "postgres://user:hunter2@db/corvo"
		h := New(Options{
			Pinger: pingerFunc(func(context.Context) error {
				return errors.New(secret)
			}),
		})
		rec := serve(h, http.MethodGet, "/readyz", nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeUnavailable) {
			t.Fatalf("code = %q, want unavailable", env.Error.Code)
		}
		if !env.Error.Retryable {
			t.Fatalf("retryable = false, want true")
		}
		rid := rec.Header().Get(HeaderRequestID)
		if rid == "" || env.Error.RequestID != rid {
			t.Fatalf("request id mismatch: header=%q body=%q", rid, env.Error.RequestID)
		}
		if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), "hunter2") {
			t.Fatalf("response leaked underlying error: %s", rec.Body.String())
		}
	})

	t.Run("nil pinger fails closed", func(t *testing.T) {
		h := New(Options{})
		rec := serve(h, http.MethodGet, "/readyz", nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeUnavailable) || !env.Error.Retryable {
			t.Fatalf("unexpected error envelope: %+v", env.Error)
		}
		rid := rec.Header().Get(HeaderRequestID)
		if rid == "" || env.Error.RequestID != rid {
			t.Fatalf("request id mismatch: header=%q body=%q", rid, env.Error.RequestID)
		}
	})

	t.Run("timeout bounded cooperative pinger", func(t *testing.T) {
		h := New(Options{
			Pinger: pingerFunc(func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}),
			ReadinessTimeout: 20 * time.Millisecond,
		})
		start := time.Now()
		rec := serve(h, http.MethodGet, "/readyz", nil)
		elapsed := time.Since(start)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("readyz took %v, timeout not enforced", elapsed)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeUnavailable) || !env.Error.Retryable {
			t.Fatalf("unexpected error envelope: %+v", env.Error)
		}
		if env.Error.RequestID == "" {
			t.Fatalf("empty request id")
		}
	})

	t.Run("timeout bounded non-cooperative pinger", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		h := New(Options{
			Pinger: pingerFunc(func(context.Context) error {
				<-release
				return nil
			}),
			ReadinessTimeout: 20 * time.Millisecond,
		})
		start := time.Now()
		rec := serve(h, http.MethodGet, "/readyz", nil)
		elapsed := time.Since(start)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("readyz took %v, timeout not enforced", elapsed)
		}
	})
}

func TestRequestID(t *testing.T) {
	h := New(Options{})

	valid := []string{
		"a",
		"req_0123456789abcdef0123456789abcdef",
		"AZaz09._-",
		strings.Repeat("a", 64),
	}
	for _, incoming := range valid {
		rec := serve(h, http.MethodGet, "/healthz", map[string]string{HeaderRequestID: incoming})
		if got := rec.Header().Get(HeaderRequestID); got != incoming {
			t.Fatalf("valid incoming %q: header = %q, want preserved", incoming, got)
		}
	}

	unique := make(map[string]bool)
	invalid := []string{
		"",
		"has space",
		"line\nbreak",
		"carriage\rreturn",
		"non-ascii-ñ",
		"slash/char",
		"colon:char",
		"semi;colon",
		"\"quoted\"",
		strings.Repeat("a", 65),
		strings.Repeat("b", 200),
	}
	for _, incoming := range invalid {
		rec := serve(h, http.MethodGet, "/healthz", map[string]string{HeaderRequestID: incoming})
		got := rec.Header().Get(HeaderRequestID)
		if got == "" {
			t.Fatalf("invalid incoming %q: missing generated request id", incoming)
		}
		if got == incoming {
			t.Fatalf("invalid incoming %q: was accepted", incoming)
		}
		if !id.Valid(id.PrefixRequest, got) {
			t.Fatalf("invalid incoming %q: generated %q is not a valid request id", incoming, got)
		}
		if unique[got] {
			t.Fatalf("generated request id repeated: %q", got)
		}
		unique[got] = true
	}

	// No incoming header at all.
	rec := serve(h, http.MethodGet, "/healthz", nil)
	got := rec.Header().Get(HeaderRequestID)
	if !id.Valid(id.PrefixRequest, got) {
		t.Fatalf("generated request id %q invalid", got)
	}
}

func TestRequestIDContextHelper(t *testing.T) {
	s := newServer(Options{})
	var fromCtx string
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fromCtx = RequestID(r.Context())
		WriteJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	}))
	rec := serve(h, http.MethodGet, "/anything", map[string]string{HeaderRequestID: "client-id.1"})
	if fromCtx != "client-id.1" {
		t.Fatalf("RequestID(ctx) = %q, want client-id.1", fromCtx)
	}
	if rec.Header().Get(HeaderRequestID) != "client-id.1" {
		t.Fatalf("response header = %q", rec.Header().Get(HeaderRequestID))
	}
	if RequestID(context.Background()) != "" {
		t.Fatalf("RequestID on empty context should be empty")
	}
}

func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	h := New(Options{})

	t.Run("404", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/unknown/path", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeNotFound) {
			t.Fatalf("code = %q, want not_found", env.Error.Code)
		}
		if env.Error.Retryable {
			t.Fatalf("retryable = true, want false")
		}
		rid := rec.Header().Get(HeaderRequestID)
		if rid == "" || env.Error.RequestID != rid {
			t.Fatalf("request id mismatch: header=%q body=%q", rid, env.Error.RequestID)
		}
	})

	t.Run("405 healthz", func(t *testing.T) {
		rec := serve(h, http.MethodPost, "/healthz", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != codeMethodNotAllowed {
			t.Fatalf("code = %q, want %q", env.Error.Code, codeMethodNotAllowed)
		}
		if env.Error.Retryable {
			t.Fatalf("retryable = true, want false")
		}
		rid := rec.Header().Get(HeaderRequestID)
		if rid == "" || env.Error.RequestID != rid {
			t.Fatalf("request id mismatch: header=%q body=%q", rid, env.Error.RequestID)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET" {
			t.Fatalf("Allow = %q, want GET", allow)
		}
	})

	t.Run("405 readyz", func(t *testing.T) {
		rec := serve(h, http.MethodDelete, "/readyz", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != codeMethodNotAllowed {
			t.Fatalf("code = %q, want %q", env.Error.Code, codeMethodNotAllowed)
		}
	})

	t.Run("unknown method and path is 404", func(t *testing.T) {
		rec := serve(h, http.MethodPost, "/unknown", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeNotFound) {
			t.Fatalf("code = %q, want not_found", env.Error.Code)
		}
	})
}

func TestPanicRecovery(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	s := newServer(Options{Logger: logger})
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			panic("boom-secret-value")
		}
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))

	rec := serve(h, http.MethodGet, "/panic", map[string]string{HeaderRequestID: "panic-req-1"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	env := decodeEnvelope(t, rec)
	if env.Error.Code != string(apperr.CodeInternal) {
		t.Fatalf("code = %q, want internal", env.Error.Code)
	}
	if env.Error.Message != "internal server error" {
		t.Fatalf("message = %q, want generic internal message", env.Error.Message)
	}
	if env.Error.Retryable {
		t.Fatalf("retryable = true, want false")
	}
	if env.Error.RequestID != "panic-req-1" || rec.Header().Get(HeaderRequestID) != "panic-req-1" {
		t.Fatalf("request id mismatch: header=%q body=%q", rec.Header().Get(HeaderRequestID), env.Error.RequestID)
	}
	if strings.Contains(rec.Body.String(), "boom-secret-value") || strings.Contains(rec.Body.String(), "goroutine") {
		t.Fatalf("panic details leaked in response: %s", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "panic-req-1") {
		t.Fatalf("panic was not logged with request id: %s", logBuf.String())
	}

	// Connection stays usable: a subsequent request through a real server works.
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL + "/panic")
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("server panic status = %d, want 500", resp.StatusCode)
	}
	resp2, err := srv.Client().Get(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("second request: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("second status = %d, want 200", resp2.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp2.Body).Decode(&body); err != nil {
		t.Fatalf("decode second response: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("second body = %+v", body)
	}
}

func TestNilLoggerDoesNotPanic(t *testing.T) {
	h := New(Options{})
	for _, target := range []string{"/healthz", "/readyz", "/missing"} {
		rec := serve(h, http.MethodGet, target, nil)
		if rec.Code == 0 {
			t.Fatalf("%s: no status", target)
		}
	}
}

func TestRequestLoggingOmitsSensitiveData(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	h := New(Options{Logger: logger})
	req := httptest.NewRequest(http.MethodPost, "/healthz", strings.NewReader("super-secret-body"))
	req.Header.Set("Authorization", "Bearer super-secret-token")
	req.Header.Set("X-Request-ID", "log-req-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	line := buf.String()
	if !strings.Contains(line, "log-req-1") {
		t.Fatalf("log missing request_id: %s", line)
	}
	if !strings.Contains(line, `"method":"POST"`) || !strings.Contains(line, `"status":405`) {
		t.Fatalf("log missing request fields: %s", line)
	}
	if strings.Contains(line, "super-secret") {
		t.Fatalf("log leaked secrets: %s", line)
	}
}

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]any{"id": "prj_1", "name": "demo"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != ContentTypeJSON {
		t.Fatalf("Content-Type = %q", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["id"] != "prj_1" || body["name"] != "demo" {
		t.Fatalf("body = %+v", body)
	}
}

func TestWriteJSONEncodeFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusOK, make(chan int))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	env := decodeEnvelope(t, rec)
	if env.Error.Code != string(apperr.CodeInternal) || !strings.Contains(env.Error.Message, "internal server error") {
		t.Fatalf("unexpected envelope: %+v", env.Error)
	}
}

func TestWriteErrorStatusMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   apperr.Code
		retry  bool
	}{
		{"invalid", apperr.Invalid("bad input"), http.StatusBadRequest, apperr.CodeInvalidArgument, false},
		{"unauthenticated", apperr.Unauthenticated("no auth"), http.StatusUnauthorized, apperr.CodeUnauthenticated, false},
		{"forbidden", apperr.Forbidden("denied"), http.StatusForbidden, apperr.CodeForbidden, false},
		{"not_found", apperr.NotFound("missing"), http.StatusNotFound, apperr.CodeNotFound, false},
		{"conflict", apperr.Conflict("conflict"), http.StatusConflict, apperr.CodeConflict, true},
		{"stale", apperr.StaleRevision("stale"), http.StatusConflict, apperr.CodeStaleRevision, false},
		{"approval", apperr.ApprovalRequired("pending"), http.StatusAccepted, apperr.CodeApprovalNeeded, false},
		{"unavailable", apperr.Unavailable("down"), http.StatusServiceUnavailable, apperr.CodeUnavailable, true},
		{"internal", apperr.Internal("secret detail"), http.StatusInternalServerError, apperr.CodeInternal, false},
		{"unknown error", errors.New("sql: syntax error near secret"), http.StatusInternalServerError, apperr.CodeInternal, false},
		{"nil error", nil, http.StatusInternalServerError, apperr.CodeInternal, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req = req.WithContext(context.WithValue(req.Context(), requestIDKey{}, "rid-1"))
			rec := httptest.NewRecorder()
			WriteError(rec, req, tc.err)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			env := decodeEnvelope(t, rec)
			if env.Error.Code != string(tc.code) {
				t.Fatalf("code = %q, want %q", env.Error.Code, tc.code)
			}
			if env.Error.Retryable != tc.retry {
				t.Fatalf("retryable = %v, want %v", env.Error.Retryable, tc.retry)
			}
			if env.Error.RequestID != "rid-1" {
				t.Fatalf("request_id = %q, want rid-1", env.Error.RequestID)
			}
			if env.Error.Message == "" {
				t.Fatalf("empty message")
			}
			if tc.status == http.StatusInternalServerError {
				if env.Error.Message != "internal server error" {
					t.Fatalf("internal message = %q, want generic", env.Error.Message)
				}
				if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "sql:") {
					t.Fatalf("leaked internal cause: %s", rec.Body.String())
				}
			}
			if env.Error.Details != nil {
				t.Fatalf("details = %v, want nil/omitted", env.Error.Details)
			}
			if strings.Contains(rec.Body.String(), `"details"`) {
				t.Fatalf("details key should be omitted when nil: %s", rec.Body.String())
			}
		})
	}
}

func TestWriteErrorDetailsIncluded(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(context.WithValue(req.Context(), requestIDKey{}, "rid-details"))
	err := apperr.Conflict("revision mismatch").WithDetails(map[string]any{
		"current_revision": 7,
		"head":             "abc",
	})
	rec := httptest.NewRecorder()
	WriteError(rec, req, err)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	env := decodeEnvelope(t, rec)
	if env.Error.Code != string(apperr.CodeConflict) {
		t.Fatalf("code = %q", env.Error.Code)
	}
	if env.Error.Details["head"] != "abc" || env.Error.Details["current_revision"] != float64(7) {
		t.Fatalf("details = %+v", env.Error.Details)
	}
}

func TestWriteErrorWrappedAppErrorKeepsCode(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	base := apperr.Forbidden("nope").WithDetails(map[string]any{"scope": "org"})
	wrapped := errors.Join(errors.New("outer"), base)
	rec := httptest.NewRecorder()
	WriteError(rec, req, wrapped)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	env := decodeEnvelope(t, rec)
	if env.Error.Code != string(apperr.CodeForbidden) {
		t.Fatalf("code = %q", env.Error.Code)
	}
	if env.Error.Details["scope"] != "org" {
		t.Fatalf("details missing: %+v", env.Error.Details)
	}
}
