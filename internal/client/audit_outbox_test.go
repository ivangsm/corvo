package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/id"
)

func TestContextBundleRequestAndResponse(t *testing.T) {
	ch := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{
			Method:     r.Method,
			Path:       r.URL.Path,
			RawQuery:   r.URL.RawQuery,
			Header:     r.Header.Clone(),
			Body:       body,
			RequestURI: r.URL.RequestURI(),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"project_id":"prj_1","bundle":{"items":[],"tokens_used":12},"truncated":false}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reqBody := map[string]any{
		"query":               "hello",
		"budget_tokens":       1200,
		"max_memory_snippets": 3,
	}
	res, err := cl.ContextBundle(context.Background(), "prj_1", reqBody)
	if err != nil {
		t.Fatalf("ContextBundle: %v", err)
	}
	if res["project_id"] != "prj_1" || res["truncated"] != false {
		t.Fatalf("result = %v", res)
	}
	bundle, ok := res["bundle"].(map[string]any)
	if !ok || bundle["tokens_used"] != float64(12) {
		t.Fatalf("bundle = %v", res["bundle"])
	}
	capReq := <-ch
	if capReq.Method != http.MethodPost || capReq.Path != "/v1/projects/prj_1/context-bundle" {
		t.Fatalf("request = %s %s", capReq.Method, capReq.Path)
	}
	if capReq.RawQuery != "" {
		t.Fatalf("query = %q, want empty", capReq.RawQuery)
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer secret-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := capReq.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if rid := capReq.Header.Get("X-Request-ID"); !id.Valid(id.PrefixRequest, rid) {
		t.Fatalf("X-Request-ID = %q, want valid request id", rid)
	}
	var sent map[string]any
	if err := json.Unmarshal(capReq.Body, &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	want := map[string]any{"query": "hello", "budget_tokens": float64(1200), "max_memory_snippets": float64(3)}
	if !reflect.DeepEqual(sent, want) {
		t.Fatalf("body = %v, want %v", sent, want)
	}
	if strings.Contains(capReq.RequestURI, "secret-token") {
		t.Fatalf("token leaked into URL: %s", capReq.RequestURI)
	}
}

func TestContextBundleEmptyBodyIsObject(t *testing.T) {
	ch := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[]}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := cl.ContextBundle(context.Background(), "prj_1", map[string]any{}); err != nil {
		t.Fatalf("ContextBundle: %v", err)
	}
	capReq := <-ch
	if strings.TrimSpace(string(capReq.Body)) != "{}" {
		t.Fatalf("body = %q, want {}", capReq.Body)
	}
}

func TestListAuditQueryAndResponse(t *testing.T) {
	ch := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"events":[{"id":"aud_1","chain_seq":7,"action":"memory.store"}],"next_after_seq":7}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := cl.ListAudit(context.Background(), "prj_1", url.Values{"limit": {"25"}, "after_seq": {"5"}})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if res["next_after_seq"] != float64(7) {
		t.Fatalf("next_after_seq = %v, want 7", res["next_after_seq"])
	}
	events, ok := res["events"].([]any)
	if !ok || len(events) != 1 {
		t.Fatalf("events = %v", res["events"])
	}
	ev, ok := events[0].(map[string]any)
	if !ok || ev["id"] != "aud_1" || ev["action"] != "memory.store" {
		t.Fatalf("event = %v", events[0])
	}
	capReq := <-ch
	if capReq.Method != http.MethodGet || capReq.Path != "/v1/projects/prj_1/audit" {
		t.Fatalf("request = %s %s", capReq.Method, capReq.Path)
	}
	wantQuery := url.Values{"limit": {"25"}, "after_seq": {"5"}}.Encode()
	if capReq.RawQuery != wantQuery {
		t.Fatalf("query = %q, want %q", capReq.RawQuery, wantQuery)
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer secret-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := capReq.Header.Get("Content-Type"); got != "" {
		t.Fatalf("GET Content-Type = %q, want empty", got)
	}
	if len(capReq.Body) != 0 {
		t.Fatalf("GET body = %q, want empty", capReq.Body)
	}
	if rid := capReq.Header.Get("X-Request-ID"); !id.Valid(id.PrefixRequest, rid) {
		t.Fatalf("X-Request-ID = %q, want valid request id", rid)
	}
}

func TestVerifyAuditSendsNoBody(t *testing.T) {
	ch := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body}
		if len(body) != 0 {
			t.Errorf("verify audit body = %q, want empty", body)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_argument","message":"unexpected body"}}`)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			t.Errorf("Content-Type = %q, want empty", ct)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"verified":true,"chain_id":"project:prj_1"}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := cl.VerifyAudit(context.Background(), "prj_1")
	if err != nil {
		t.Fatalf("VerifyAudit: %v", err)
	}
	if res["verified"] != true || res["chain_id"] != "project:prj_1" {
		t.Fatalf("result = %v", res)
	}
	capReq := <-ch
	if capReq.Method != http.MethodPost || capReq.Path != "/v1/projects/prj_1/audit/verify" {
		t.Fatalf("request = %s %s", capReq.Method, capReq.Path)
	}
	if capReq.RawQuery != "" {
		t.Fatalf("query = %q, want empty", capReq.RawQuery)
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer tok" {
		t.Fatalf("Authorization = %q", got)
	}
	if rid := capReq.Header.Get("X-Request-ID"); !id.Valid(id.PrefixRequest, rid) {
		t.Fatalf("X-Request-ID = %q, want valid request id", rid)
	}
}

func TestListOutboxQueryAndResponse(t *testing.T) {
	ch := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"events":[{"id":"out_1","sequence":3,"event_type":"memory.stored"}],"next_after_sequence":3}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	params := url.Values{"after_sequence": {"2"}, "limit": {"10"}, "project_id": {"prj_1"}}
	res, err := cl.ListOutbox(context.Background(), params)
	if err != nil {
		t.Fatalf("ListOutbox: %v", err)
	}
	if res["next_after_sequence"] != float64(3) {
		t.Fatalf("next_after_sequence = %v, want 3", res["next_after_sequence"])
	}
	events, ok := res["events"].([]any)
	if !ok || len(events) != 1 {
		t.Fatalf("events = %v", res["events"])
	}
	ev, ok := events[0].(map[string]any)
	if !ok || ev["id"] != "out_1" || ev["event_type"] != "memory.stored" {
		t.Fatalf("event = %v", events[0])
	}
	capReq := <-ch
	if capReq.Method != http.MethodGet || capReq.Path != "/v1/outbox" {
		t.Fatalf("request = %s %s", capReq.Method, capReq.Path)
	}
	if capReq.RawQuery != params.Encode() {
		t.Fatalf("query = %q, want %q", capReq.RawQuery, params.Encode())
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer secret-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := capReq.Header.Get("Content-Type"); got != "" {
		t.Fatalf("GET Content-Type = %q, want empty", got)
	}
	if len(capReq.Body) != 0 {
		t.Fatalf("GET body = %q, want empty", capReq.Body)
	}
	if rid := capReq.Header.Get("X-Request-ID"); !id.Valid(id.PrefixRequest, rid) {
		t.Fatalf("X-Request-ID = %q, want valid request id", rid)
	}
}

func TestNewEndpointPathsEscapeProjectID(t *testing.T) {
	projectID := "prj/1 2"
	escaped := "prj%2F1%202"
	cases := []struct {
		name   string
		path   string
		method string
		call   func(context.Context, *Client) error
	}{
		{"ContextBundle", "/context-bundle", http.MethodPost, func(ctx context.Context, c *Client) error {
			_, err := c.ContextBundle(ctx, projectID, map[string]any{})
			return err
		}},
		{"ListAudit", "/audit", http.MethodGet, func(ctx context.Context, c *Client) error {
			_, err := c.ListAudit(ctx, projectID, nil)
			return err
		}},
		{"VerifyAudit", "/audit/verify", http.MethodPost, func(ctx context.Context, c *Client) error {
			_, err := c.VerifyAudit(ctx, projectID)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan capturedRequest, 1)
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, RequestURI: r.URL.RequestURI()}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			})
			cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := tc.call(context.Background(), cl); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			capReq := <-ch
			wantURI := "/v1/projects/" + escaped + tc.path
			if capReq.Method != tc.method || capReq.RequestURI != wantURI {
				t.Fatalf("request = %s %s, want %s %s", capReq.Method, capReq.RequestURI, tc.method, wantURI)
			}
		})
	}
}

func TestNewEndpointAPIErrorEnvelope(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"audit_chain_broken","message":"audit chain verification failed","details":{"reason":"hash mismatch"},"retryable":false,"request_id":"req_audit_err"}}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cases := []struct {
		name string
		call func() (map[string]any, error)
	}{
		{"ContextBundle", func() (map[string]any, error) {
			return cl.ContextBundle(context.Background(), "prj_1", map[string]any{"query": "q"})
		}},
		{"ListAudit", func() (map[string]any, error) {
			return cl.ListAudit(context.Background(), "prj_1", nil)
		}},
		{"VerifyAudit", func() (map[string]any, error) {
			return cl.VerifyAudit(context.Background(), "prj_1")
		}},
		{"ListOutbox", func() (map[string]any, error) {
			return cl.ListOutbox(context.Background(), nil)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tc.call()
			if err == nil {
				t.Fatalf("%s succeeded, want error", tc.name)
			}
			if res != nil {
				t.Fatalf("result = %v, want nil", res)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error type = %T, want *APIError: %v", err, err)
			}
			if apiErr.Code != "audit_chain_broken" || apiErr.Message != "audit chain verification failed" ||
				apiErr.RequestID != "req_audit_err" || apiErr.StatusCode != http.StatusConflict ||
				apiErr.Retryable {
				t.Fatalf("APIError = %+v", apiErr)
			}
			if apiErr.Details["reason"] != "hash mismatch" {
				t.Fatalf("Details = %v", apiErr.Details)
			}
			if strings.Contains(err.Error(), "secret-token") {
				t.Fatalf("error leaked token: %v", err)
			}
		})
	}
}
