package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestAuditOutboxContextBundleCommands(t *testing.T) {
	type commandCase struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantQuery  url.Values
		wantBody   any // nil means expect no request body
		respBody   string
		wantResult any
	}
	cases := []commandCase{
		{
			name: "context-bundle with all flags",
			args: []string{"context-bundle", "--project", "prj_1", "--query", "hello",
				"--budget-tokens", "1500", "--max-memory-snippets", "4", "--response-format", "full"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/context-bundle",
			wantBody: map[string]any{"query": "hello", "budget_tokens": 1500, "max_memory_snippets": 4, "response_format": "full"},
			respBody: `{"project_id":"prj_1","bundle":{"items":[]}}`,
			wantResult: map[string]any{
				"project_id": "prj_1", "bundle": map[string]any{"items": []any{}},
			},
		},
		{
			name:       "context-bundle compact response format",
			args:       []string{"context-bundle", "--project", "prj_1", "--query", "hello", "--response-format", "compact"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/context-bundle",
			wantBody: map[string]any{"query": "hello", "response_format": "compact"},
			respBody: `{"instructions":[],"lessons":[],"citations":[],"used_tokens":0,"budget_tokens":1000,"payload_tokens_estimate":50}`,
			wantResult: map[string]any{
				"instructions": []any{}, "lessons": []any{}, "citations": []any{},
				"used_tokens": float64(0), "budget_tokens": float64(1000), "payload_tokens_estimate": float64(50),
			},
		},
		{
			name:       "context-bundle omits optional flags",
			args:       []string{"context-bundle", "--project", "prj_1"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/context-bundle",
			wantBody: map[string]any{},
			respBody: `{"items":[],"truncated":false}`,
			wantResult: map[string]any{
				"items": []any{}, "truncated": false,
			},
		},
		{
			name:       "context-bundle partial flags",
			args:       []string{"context-bundle", "--project", "prj_1", "--budget-tokens", "0"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/context-bundle",
			wantBody:   map[string]any{"budget_tokens": 0},
			respBody:   `{"items":[]}`,
			wantResult: map[string]any{"items": []any{}},
		},
		{
			name:       "audit list with params",
			args:       []string{"audit", "list", "--project", "prj_1", "--limit", "200", "--after-seq", "0"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/audit",
			wantQuery: url.Values{"limit": {"200"}, "after_seq": {"0"}},
			respBody:  `{"events":[{"id":"aud_1","chain_seq":1}],"next_after_seq":1}`,
			wantResult: map[string]any{
				"events":         []any{map[string]any{"id": "aud_1", "chain_seq": float64(1)}},
				"next_after_seq": float64(1),
			},
		},
		{
			name:       "audit list without params",
			args:       []string{"audit", "list", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/audit",
			respBody: `{"events":[],"next_after_seq":0}`,
			wantResult: map[string]any{
				"events": []any{}, "next_after_seq": float64(0),
			},
		},
		{
			name:       "audit verify",
			args:       []string{"audit", "verify", "--project", "prj_1"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/audit/verify",
			respBody: `{"verified":true,"chain_id":"project:prj_1"}`,
			wantResult: map[string]any{
				"verified": true, "chain_id": "project:prj_1",
			},
		},
		{
			name:       "outbox list with params",
			args:       []string{"outbox", "list", "--after-sequence", "5", "--limit", "50", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/outbox",
			wantQuery: url.Values{"after_sequence": {"5"}, "limit": {"50"}, "project_id": {"prj_1"}},
			respBody:  `{"events":[{"id":"out_1","sequence":6}],"next_after_sequence":6}`,
			wantResult: map[string]any{
				"events":              []any{map[string]any{"id": "out_1", "sequence": float64(6)}},
				"next_after_sequence": float64(6),
			},
		},
		{
			name:       "outbox list without params",
			args:       []string{"outbox", "list"},
			wantMethod: http.MethodGet, wantPath: "/v1/outbox",
			respBody: `{"events":[],"next_after_sequence":0}`,
			wantResult: map[string]any{
				"events": []any{}, "next_after_sequence": float64(0),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqCh := make(chan recordedRequest, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				reqCh <- recordedRequest{
					Method:   r.Method,
					Path:     r.URL.Path,
					RawQuery: r.URL.RawQuery,
					Header:   r.Header.Clone(),
					Body:     body,
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.respBody)
			}))
			defer srv.Close()

			env := map[string]string{
				"CORVO_URL":   srv.URL,
				"CORVO_TOKEN": normalTokenSecret,
			}
			res := runCLI(t, tc.args, "", env)
			if res.code != ExitOK {
				t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitOK, res.stderr)
			}
			if res.stderr != "" {
				t.Fatalf("stderr = %q, want empty", res.stderr)
			}
			if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
				t.Fatalf("configured token leaked into output")
			}
			var gotOutput any
			if err := json.Unmarshal([]byte(res.stdout), &gotOutput); err != nil {
				t.Fatalf("stdout is not valid JSON: %v; stdout=%q", err, res.stdout)
			}
			if !reflect.DeepEqual(gotOutput, tc.wantResult) {
				t.Fatalf("stdout = %s, want %v", res.stdout, tc.wantResult)
			}

			var req recordedRequest
			select {
			case req = <-reqCh:
			default:
				t.Fatalf("server received no request")
			}
			if req.Method != tc.wantMethod {
				t.Fatalf("method = %s, want %s", req.Method, tc.wantMethod)
			}
			if req.Path != tc.wantPath {
				t.Fatalf("path = %s, want %s", req.Path, tc.wantPath)
			}
			if req.RawQuery != tc.wantQuery.Encode() {
				t.Fatalf("query = %q, want %q", req.RawQuery, tc.wantQuery.Encode())
			}
			if got := req.Header.Get("Authorization"); got != "Bearer "+normalTokenSecret {
				t.Fatalf("Authorization = %q, want bearer token", got)
			}
			if req.Header.Get("X-Request-ID") == "" {
				t.Fatalf("X-Request-ID is empty")
			}
			if tc.wantBody == nil {
				if len(bytes.TrimSpace(req.Body)) != 0 {
					t.Fatalf("request body = %q, want empty", req.Body)
				}
				if ct := req.Header.Get("Content-Type"); ct != "" {
					t.Fatalf("Content-Type = %q, want empty", ct)
				}
			} else {
				if ct := req.Header.Get("Content-Type"); ct != "application/json" {
					t.Fatalf("Content-Type = %q, want application/json", ct)
				}
				assertJSONEqual(t, req.Body, tc.wantBody)
			}
		})
	}
}

func TestAuditOutboxContextBundleUsageExit2WithoutRequest(t *testing.T) {
	srv, called := newUncalledServer(t)
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	cases := [][]string{
		{"context-bundle"},
		{"context-bundle", "--project", "prj_1", "--bogus"},
		{"context-bundle", "--project", "prj_1", "extra"},
		{"context-bundle", "--project", "prj_1", "--budget-tokens", "-1"},
		{"context-bundle", "--project", "prj_1", "--max-memory-snippets", "-1"},
		{"context-bundle", "--project", "prj_1", "--response-format", "brief"},
		{"context-bundle", "--project", "prj_1", "--response-format", ""},
		{"context-bundle", "--project", "prj_1", "--budget-tokens", "abc"},
		{"audit"},
		{"audit", "bogus"},
		{"audit", "list"},
		{"audit", "list", "--project", "prj_1", "--limit", "0"},
		{"audit", "list", "--project", "prj_1", "--limit", "201"},
		{"audit", "list", "--project", "prj_1", "--after-seq", "-1"},
		{"audit", "list", "--project", "prj_1", "--unknown", "x"},
		{"audit", "verify"},
		{"audit", "verify", "--project", "prj_1", "--unknown"},
		{"outbox"},
		{"outbox", "bogus"},
		{"outbox", "list", "--limit", "0"},
		{"outbox", "list", "--limit", "201"},
		{"outbox", "list", "--after-sequence", "-1"},
		{"outbox", "list", "--unknown", "x"},
	}
	for _, args := range cases {
		res := runCLI(t, args, "", env)
		if res.code != ExitUsage {
			t.Fatalf("args %v exit code = %d, want %d; stderr=%q", args, res.code, ExitUsage, res.stderr)
		}
		if res.stderr == "" {
			t.Fatalf("args %v produced empty stderr", args)
		}
		if res.stdout != "" {
			t.Fatalf("args %v produced stdout %q, want empty", args, res.stdout)
		}
		if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
			t.Fatalf("args %v leaked configured token", args)
		}
	}
	if called.Load() {
		t.Fatalf("usage errors must not contact the API")
	}
}

func TestAuditOutboxContextBundleAPIErrorExit1(t *testing.T) {
	cases := [][]string{
		{"context-bundle", "--project", "prj_1"},
		{"audit", "list", "--project", "prj_1"},
		{"audit", "verify", "--project", "prj_1"},
		{"outbox", "list"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"error":{"code":"conflict_error","message":"project conflict","details":{},"retryable":false,"request_id":"req_cli_err"}}`)
			}))
			defer srv.Close()
			env := map[string]string{
				"CORVO_URL":   srv.URL,
				"CORVO_TOKEN": normalTokenSecret,
			}
			res := runCLI(t, args, "", env)
			if res.code != ExitRuntime {
				t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitRuntime, res.stderr)
			}
			if res.stdout != "" {
				t.Fatalf("stdout = %q, want empty", res.stdout)
			}
			for _, want := range []string{"conflict_error", "project conflict", "req_cli_err", "409"} {
				if !strings.Contains(res.stderr, want) {
					t.Fatalf("stderr = %q, want substring %q", res.stderr, want)
				}
			}
			if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
				t.Fatalf("configured token leaked into error output")
			}
		})
	}
}
