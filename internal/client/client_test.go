package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/id"
)

type capturedRequest struct {
	Method     string
	Path       string
	RawQuery   string
	Header     http.Header
	Body       []byte
	RequestURI string
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestNewValidatesConfigAndTrimsTrailingSlash(t *testing.T) {
	invalid := []string{
		"",
		"ftp://example.com",
		"http://",
		"http://example.com?x=1",
		"http://example.com#frag",
		"http://user:pass@example.com",
	}
	for _, base := range invalid {
		if _, err := New(Config{BaseURL: base}); err == nil {
			t.Fatalf("New(Config{BaseURL: %q}) succeeded, want error", base)
		}
	}

	var hits []string
	var mu sync.Mutex
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})

	cl, err := New(Config{BaseURL: srv.URL + "///"})
	if err != nil {
		t.Fatalf("New valid config: %v", err)
	}
	if cl.baseURL != srv.URL {
		t.Fatalf("baseURL = %q, want %q", cl.baseURL, srv.URL)
	}
	if cl.httpClient.Timeout != DefaultTimeout {
		t.Fatalf("default timeout = %v, want %v", cl.httpClient.Timeout, DefaultTimeout)
	}
	if _, err := cl.Health(context.Background()); err != nil {
		t.Fatalf("Health: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 1 || hits[0] != "/healthz" {
		t.Fatalf("hits = %v, want [/healthz]", hits)
	}

	custom := &http.Client{Timeout: 2 * time.Second}
	cl, err = New(Config{BaseURL: srv.URL, HTTPClient: custom})
	if err != nil {
		t.Fatalf("New with custom HTTP client: %v", err)
	}
	if cl.httpClient != custom {
		t.Fatalf("custom HTTP client was not preserved")
	}
}

func TestRequestHeadersAuthBodyAndRequestID(t *testing.T) {
	ch := make(chan capturedRequest, 4)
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
		switch r.URL.Path {
		case "/v1/workspaces":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"wsp_1","name":"WS"}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	})

	cl, err := New(Config{
		BaseURL:        srv.URL + "/",
		Token:          "normal-secret-token",
		BootstrapToken: "bootstrap-secret-token",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := cl.CreateWorkspace(context.Background(), "WS")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if res["id"] != "wsp_1" {
		t.Fatalf("workspace id = %v, want wsp_1", res["id"])
	}
	capReq := <-ch
	if capReq.Method != http.MethodPost || capReq.Path != "/v1/workspaces" {
		t.Fatalf("request = %s %s, want POST /v1/workspaces", capReq.Method, capReq.Path)
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer normal-secret-token" {
		t.Fatalf("Authorization = %q, want normal bearer token", got)
	}
	if got := capReq.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	rid := capReq.Header.Get("X-Request-ID")
	if !id.Valid(id.PrefixRequest, rid) {
		t.Fatalf("X-Request-ID = %q, want valid %s_* id", rid, id.PrefixRequest)
	}
	var sent map[string]any
	if err := json.Unmarshal(capReq.Body, &sent); err != nil {
		t.Fatalf("decode sent body: %v", err)
	}
	if sent["name"] != "WS" {
		t.Fatalf("sent body = %v, want name WS", sent)
	}

	// Public Do with query and nil body.
	query := url.Values{"b": {"2"}, "a": {"1"}}
	raw, err := cl.Do(context.Background(), http.MethodGet, "/v1/anything", query, nil)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("Do body = %q", raw)
	}
	capReq = <-ch
	if capReq.Method != http.MethodGet || capReq.Path != "/v1/anything" {
		t.Fatalf("request = %s %s", capReq.Method, capReq.Path)
	}
	if capReq.RawQuery != "a=1&b=2" {
		t.Fatalf("query = %q, want a=1&b=2", capReq.RawQuery)
	}
	if got := capReq.Header.Get("Content-Type"); got != "" {
		t.Fatalf("GET Content-Type = %q, want empty", got)
	}
	if len(capReq.Body) != 0 {
		t.Fatalf("GET body = %q, want empty", capReq.Body)
	}
	if got := capReq.Header.Get("Authorization"); got != "Bearer normal-secret-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if !id.Valid(id.PrefixRequest, capReq.Header.Get("X-Request-ID")) {
		t.Fatalf("X-Request-ID = %q, want valid", capReq.Header.Get("X-Request-ID"))
	}
}

func TestCallerSuppliedRequestID(t *testing.T) {
	ch := make(chan string, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		ch <- r.Header.Get("X-Request-ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	cl, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := WithRequestID(context.Background(), "caller-supplied-id")
	if _, err := cl.Health(ctx); err != nil {
		t.Fatalf("Health: %v", err)
	}
	if got := <-ch; got != "caller-supplied-id" {
		t.Fatalf("X-Request-ID = %q, want caller-supplied-id", got)
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"stale_revision","message":"revision is stale","details":{"current":2},"retryable":false,"request_id":"req_from_envelope"}}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	status, result, err := cl.StoreMemory(context.Background(), "prj_1", map[string]any{"key": "k"})
	if err == nil {
		t.Fatalf("StoreMemory succeeded, want error")
	}
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want 409", status)
	}
	if result != nil {
		t.Fatalf("result = %v, want nil", result)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type = %T, want *APIError: %v", err, err)
	}
	if apiErr.Code != "stale_revision" || apiErr.Message != "revision is stale" ||
		apiErr.Retryable || apiErr.RequestID != "req_from_envelope" ||
		apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("APIError = %+v", apiErr)
	}
	if len(apiErr.Details) != 1 || apiErr.Details["current"] != float64(2) {
		t.Fatalf("Details = %v", apiErr.Details)
	}
	msg := apiErr.Error()
	for _, want := range []string{"stale_revision", "revision is stale", "req_from_envelope", "409"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("Error() = %q, want substring %q", msg, want)
		}
	}
}

func TestAPIErrorFallbackDoesNotLeakRawBody(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"plain text", http.StatusUnauthorized, "Authorization: Bearer raw-secret-token-value"},
		{"json without envelope", http.StatusBadRequest, `{"hello":"raw-secret-token-value"}`},
		{"empty body", http.StatusInternalServerError, ""},
		{"envelope with wrong shape", http.StatusBadGateway, `{"error":"raw-secret-token-value"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-ID", "req_header_fallback")
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			cl, err := New(Config{BaseURL: srv.URL, Token: "raw-secret-token-value"})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			_, err = cl.Me(context.Background())
			if err == nil {
				t.Fatalf("Me succeeded, want error")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error type = %T, want *APIError", err)
			}
			if apiErr.StatusCode != tc.status {
				t.Fatalf("StatusCode = %d, want %d", apiErr.StatusCode, tc.status)
			}
			if apiErr.RequestID != "req_header_fallback" {
				t.Fatalf("RequestID = %q, want req_header_fallback", apiErr.RequestID)
			}
			if apiErr.Code != "http_error" {
				t.Fatalf("Code = %q, want http_error", apiErr.Code)
			}
			if apiErr.Message == "" {
				t.Fatalf("Message is empty")
			}
			if strings.Contains(apiErr.Message, "raw-secret-token-value") || strings.Contains(err.Error(), "raw-secret-token-value") {
				t.Fatalf("error leaked raw body: %v", err)
			}
			if strings.Contains(err.Error(), "Authorization") {
				t.Fatalf("error leaked raw body: %v", err)
			}
		})
	}
}

func TestNoContentAndEmptyResponses(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tokens/tok_1":
			w.WriteHeader(http.StatusNoContent)
		case "/v1/projects/prj_1/graph/edges/edg_1":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := cl.RevokeToken(context.Background(), "tok_1"); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if err := cl.RetireEdge(context.Background(), "prj_1", "edg_1"); err != nil {
		t.Fatalf("RetireEdge: %v", err)
	}
	raw, err := cl.Do(context.Background(), http.MethodDelete, "/v1/tokens/tok_1", nil, nil)
	if err != nil {
		t.Fatalf("Do 204: %v", err)
	}
	if raw != nil {
		t.Fatalf("Do 204 body = %v, want nil", raw)
	}
	// 200 with empty body is accepted.
	res, err := cl.Me(context.Background())
	if err != nil {
		t.Fatalf("Me empty body: %v", err)
	}
	if res != nil {
		t.Fatalf("Me result = %v, want nil", res)
	}
}

func TestStoreMemoryStatusDistinguishesCreatedAndUpdated(t *testing.T) {
	var mu sync.Mutex
	statuses := []int{http.StatusCreated, http.StatusOK}
	calls := 0
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		status := statuses[calls%len(statuses)]
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusCreated {
			_, _ = io.WriteString(w, `{"created":true}`)
		} else {
			_, _ = io.WriteString(w, `{"created":false}`)
		}
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	status, res, err := cl.StoreMemory(context.Background(), "prj_1", map[string]any{"key": "k"})
	if err != nil {
		t.Fatalf("StoreMemory first: %v", err)
	}
	if status != http.StatusCreated || res["created"] != true {
		t.Fatalf("first status=%d result=%v, want 201/created", status, res)
	}
	status, res, err = cl.StoreMemory(context.Background(), "prj_1", map[string]any{"key": "k"})
	if err != nil {
		t.Fatalf("StoreMemory second: %v", err)
	}
	if status != http.StatusOK || res["created"] != false {
		t.Fatalf("second status=%d result=%v, want 200/updated", status, res)
	}
}

func TestContextCancellationAndTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-block:
		}
	})
	t.Cleanup(func() { close(block) })

	cl, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cl.Health(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Health error = %v, want context.Canceled", err)
	}

	shortTimeout, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	start := time.Now()
	if _, err := cl.Health(shortTimeout); err == nil {
		t.Fatalf("timed out Health succeeded, want error")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}

	timeoutClient := &http.Client{Timeout: 50 * time.Millisecond}
	clTimeout, err := New(Config{BaseURL: srv.URL, HTTPClient: timeoutClient})
	if err != nil {
		t.Fatalf("New timeout client: %v", err)
	}
	if _, err := clTimeout.Health(context.Background()); err == nil {
		t.Fatalf("client-timeout Health succeeded, want error")
	} else if !strings.Contains(strings.ToLower(err.Error()), "timeout") && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("client-timeout error = %v, want timeout", err)
	}
}

func TestBootstrapUsesBootstrapTokenNotNormalToken(t *testing.T) {
	ch := make(chan capturedRequest, 2)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/bootstrap" {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"organization":{"id":"org_1"},"owner":{"id":"prn_1"},"token":{"plain":"issued-token","token":{"id":"tok_1"}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"principal":{"id":"prn_1"}}`)
	})
	cl, err := New(Config{
		BaseURL:        srv.URL,
		Token:          "normal-secret-token",
		BootstrapToken: "bootstrap-secret-token",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := cl.Bootstrap(context.Background(), BootstrapRequest{
		OrganizationName: "Acme",
		OwnerDisplayName: "Ivan",
		OwnerEmail:       "ivan@example.com",
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, ok := res["organization"]; !ok {
		t.Fatalf("Bootstrap response missing organization: %v", res)
	}
	bootReq := <-ch
	if got := bootReq.Header.Get("Authorization"); got != "Bearer bootstrap-secret-token" {
		t.Fatalf("bootstrap Authorization = %q, want bootstrap token", got)
	}
	if bootReq.Method != http.MethodPost || bootReq.Path != "/v1/bootstrap" {
		t.Fatalf("bootstrap request = %s %s", bootReq.Method, bootReq.Path)
	}
	var bootBody map[string]any
	if err := json.Unmarshal(bootReq.Body, &bootBody); err != nil {
		t.Fatalf("decode bootstrap body: %v", err)
	}
	wantBootBody := map[string]any{
		"organization_name":  "Acme",
		"owner_display_name": "Ivan",
		"owner_email":        "ivan@example.com",
	}
	if !reflect.DeepEqual(bootBody, wantBootBody) {
		t.Fatalf("bootstrap body = %v, want %v", bootBody, wantBootBody)
	}

	if _, err := cl.Me(context.Background()); err != nil {
		t.Fatalf("Me: %v", err)
	}
	meReq := <-ch
	if got := meReq.Header.Get("Authorization"); got != "Bearer normal-secret-token" {
		t.Fatalf("me Authorization = %q, want normal token", got)
	}
}

func TestDecodeList(t *testing.T) {
	items, err := decodeList([]byte(`{"memories":[{"key":"k1"},{"key":"k2"}]}`), "memories")
	if err != nil {
		t.Fatalf("decodeList: %v", err)
	}
	if len(items) != 2 || items[0]["key"] != "k1" {
		t.Fatalf("items = %v", items)
	}
	items, err = decodeList([]byte(`{"memories":null}`), "memories")
	if err != nil {
		t.Fatalf("decodeList null: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Fatalf("null list = %#v, want non-nil empty", items)
	}
	items, err = decodeList([]byte(`{}`), "memories")
	if err != nil {
		t.Fatalf("decodeList missing key: %v", err)
	}
	if items == nil || len(items) != 0 {
		t.Fatalf("missing list = %#v, want non-nil empty", items)
	}
	items, err = decodeList(nil, "memories")
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("empty data list = %#v, %v", items, err)
	}
}

func TestListPrincipalsPreservesRootAgentProfiles(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"principals":[{"id":"prn_1","kind":"agent"}],"agent_profiles":[{"id":"agp_1","principal_id":"prn_1","provider":"p","model":"m"}]}`)
	})
	cl, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := cl.ListPrincipals(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(res.Principals) != 1 || len(res.AgentProfiles) != 1 || res.AgentProfiles[0]["principal_id"] != "prn_1" {
		t.Fatalf("ListPrincipals = %+v, want root principals and agent_profiles", res)
	}
	empty, err := func() (ListPrincipalsResponse, error) {
		srv2 := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"principals":null}`)
		})
		cl2, err := New(Config{BaseURL: srv2.URL})
		if err != nil {
			return ListPrincipalsResponse{}, err
		}
		return cl2.ListPrincipals(context.Background(), nil)
	}()
	if err != nil {
		t.Fatalf("ListPrincipals null: %v", err)
	}
	if empty.Principals == nil || empty.AgentProfiles == nil {
		t.Fatalf("ListPrincipals null = %+v, want non-nil slices", empty)
	}
}

func TestAllEndpointRoutes(t *testing.T) {
	expires := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	responseBody := `{"workspaces":[{"id":"one"}],"projects":[{"id":"one"}],"principals":[{"id":"one"}],"agent_profiles":[{"id":"one"}],"tokens":[{"id":"one"}],"memories":[{"id":"one"}],"revisions":[{"id":"one"}],"tasks":[{"id":"one"}],"instructions":[{"id":"one"}],"conflicts":[{"id":"one"}],"confirmations":[{"id":"one"}],"events":[{"id":"one"}],"lessons":[{"id":"one"}]}`

	type routeCase struct {
		name       string
		call       func(context.Context, *Client) error
		method     string
		path       string
		query      url.Values
		wantStatus int
		bootstrap  bool
	}
	cases := []routeCase{
		{name: "Health", method: http.MethodGet, path: "/healthz", call: func(ctx context.Context, c *Client) error { _, err := c.Health(ctx); return err }},
		{name: "Ready", method: http.MethodGet, path: "/readyz", call: func(ctx context.Context, c *Client) error { _, err := c.Ready(ctx); return err }},
		{name: "Bootstrap", method: http.MethodPost, path: "/v1/bootstrap", bootstrap: true, call: func(ctx context.Context, c *Client) error {
			_, err := c.Bootstrap(ctx, BootstrapRequest{OrganizationName: "O", OwnerDisplayName: "D", OwnerEmail: "e@x"})
			return err
		}},
		{name: "Me", method: http.MethodGet, path: "/v1/me", call: func(ctx context.Context, c *Client) error { _, err := c.Me(ctx); return err }},
		{name: "CreateWorkspace", method: http.MethodPost, path: "/v1/workspaces", call: func(ctx context.Context, c *Client) error {
			_, err := c.CreateWorkspace(ctx, "WS")
			return err
		}},
		{name: "ListWorkspaces", method: http.MethodGet, path: "/v1/workspaces", query: url.Values{"limit": {"10"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListWorkspaces(ctx, url.Values{"limit": {"10"}})
			return err
		}},
		{name: "CreateProject", method: http.MethodPost, path: "/v1/projects", call: func(ctx context.Context, c *Client) error {
			_, err := c.CreateProject(ctx, "wsp_1", "P", "D")
			return err
		}},
		{name: "ListProjects", method: http.MethodGet, path: "/v1/projects", query: url.Values{"workspace_id": {"wsp_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListProjects(ctx, "wsp_1")
			return err
		}},
		{name: "CreatePrincipal", method: http.MethodPost, path: "/v1/principals", call: func(ctx context.Context, c *Client) error {
			_, err := c.CreatePrincipal(ctx, map[string]any{"kind": "human"})
			return err
		}},
		{name: "ListPrincipals", method: http.MethodGet, path: "/v1/principals", query: url.Values{"limit": {"5"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListPrincipals(ctx, url.Values{"limit": {"5"}})
			return err
		}},
		{name: "ListTokens", method: http.MethodGet, path: "/v1/tokens", call: func(ctx context.Context, c *Client) error {
			_, err := c.ListTokens(ctx, nil)
			return err
		}},
		{name: "IssueToken", method: http.MethodPost, path: "/v1/principals/prn_1/tokens", call: func(ctx context.Context, c *Client) error {
			_, err := c.IssueToken(ctx, "prn_1", "lbl", &expires)
			return err
		}},
		{name: "RevokeToken", method: http.MethodDelete, path: "/v1/tokens/tok_1", wantStatus: http.StatusNoContent, call: func(ctx context.Context, c *Client) error {
			return c.RevokeToken(ctx, "tok_1")
		}},
		{name: "StoreMemory", method: http.MethodPost, path: "/v1/projects/prj_1/memories", call: func(ctx context.Context, c *Client) error {
			_, _, err := c.StoreMemory(ctx, "prj_1", map[string]any{"key": "k"})
			return err
		}},
		{name: "ListManifest", method: http.MethodGet, path: "/v1/projects/prj_1/memories", call: func(ctx context.Context, c *Client) error {
			_, err := c.ListManifest(ctx, "prj_1")
			return err
		}},
		{name: "GetMemory", method: http.MethodGet, path: "/v1/projects/prj_1/memories/by-key", query: url.Values{"key": {"k1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.GetMemory(ctx, "prj_1", "k1")
			return err
		}},
		{name: "MemoryHistory", method: http.MethodGet, path: "/v1/projects/prj_1/memories/history", query: url.Values{"key": {"k1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.MemoryHistory(ctx, "prj_1", "k1")
			return err
		}},
		{name: "ArchiveMemory", method: http.MethodPost, path: "/v1/projects/prj_1/memories/archive", call: func(ctx context.Context, c *Client) error {
			_, err := c.ArchiveMemory(ctx, "prj_1", "k1", "old")
			return err
		}},
		{name: "RestoreMemory", method: http.MethodPost, path: "/v1/projects/prj_1/memories/restore", call: func(ctx context.Context, c *Client) error {
			_, err := c.RestoreMemory(ctx, "prj_1", "k1")
			return err
		}},
		{name: "IndexMemory", method: http.MethodPost, path: "/v1/projects/prj_1/memories/index", call: func(ctx context.Context, c *Client) error {
			_, err := c.IndexMemory(ctx, "prj_1", "k1")
			return err
		}},
		{name: "LinkEdge", method: http.MethodPost, path: "/v1/projects/prj_1/graph/edges", call: func(ctx context.Context, c *Client) error {
			_, err := c.LinkEdge(ctx, "prj_1", map[string]any{"relation": "supports"})
			return err
		}},
		{name: "RetireEdge", method: http.MethodDelete, path: "/v1/projects/prj_1/graph/edges/edg_1", wantStatus: http.StatusNoContent, call: func(ctx context.Context, c *Client) error {
			return c.RetireEdge(ctx, "prj_1", "edg_1")
		}},
		{name: "TraverseGraph", method: http.MethodGet, path: "/v1/projects/prj_1/graph/traverse", query: url.Values{"depth": {"2"}, "direction": {"out"}, "kind": {"memory"}, "ref": {"k1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.TraverseGraph(ctx, "prj_1", url.Values{"depth": {"2"}, "direction": {"out"}, "kind": {"memory"}, "ref": {"k1"}})
			return err
		}},
		{name: "Search", method: http.MethodPost, path: "/v1/projects/prj_1/search", call: func(ctx context.Context, c *Client) error {
			_, err := c.Search(ctx, "prj_1", map[string]any{"query": "q"})
			return err
		}},
		{name: "Context", method: http.MethodPost, path: "/v1/projects/prj_1/context", call: func(ctx context.Context, c *Client) error {
			_, err := c.Context(ctx, "prj_1", map[string]any{"query": "q"})
			return err
		}},
		{name: "UpsertWorkflow", method: http.MethodPut, path: "/v1/projects/prj_1/workflow", call: func(ctx context.Context, c *Client) error {
			_, err := c.UpsertWorkflow(ctx, "prj_1", map[string]any{"name": "wf"})
			return err
		}},
		{name: "GetWorkflow", method: http.MethodGet, path: "/v1/projects/prj_1/workflow", call: func(ctx context.Context, c *Client) error {
			_, err := c.GetWorkflow(ctx, "prj_1")
			return err
		}},
		{name: "CreateTask", method: http.MethodPost, path: "/v1/projects/prj_1/tasks", call: func(ctx context.Context, c *Client) error {
			_, err := c.CreateTask(ctx, "prj_1", map[string]any{"title": "t"})
			return err
		}},
		{name: "ListTasks", method: http.MethodGet, path: "/v1/projects/prj_1/tasks", query: url.Values{"status": {"open"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListTasks(ctx, "prj_1", url.Values{"status": {"open"}})
			return err
		}},
		{name: "GetTask", method: http.MethodGet, path: "/v1/projects/prj_1/tasks/tsk_1", call: func(ctx context.Context, c *Client) error {
			_, err := c.GetTask(ctx, "prj_1", "tsk_1")
			return err
		}},
		{name: "ClaimTask", method: http.MethodPost, path: "/v1/projects/prj_1/tasks/claim", call: func(ctx context.Context, c *Client) error {
			_, err := c.ClaimTask(ctx, "prj_1", map[string]any{"lease_ttl_seconds": 60})
			return err
		}},
		{name: "RenewLease", method: http.MethodPost, path: "/v1/projects/prj_1/tasks/tsk_1/lease/renew", call: func(ctx context.Context, c *Client) error {
			_, err := c.RenewLease(ctx, "prj_1", "tsk_1", map[string]any{"lease_id": "l"})
			return err
		}},
		{name: "TransitionTask", method: http.MethodPost, path: "/v1/projects/prj_1/tasks/tsk_1/transition", call: func(ctx context.Context, c *Client) error {
			_, err := c.TransitionTask(ctx, "prj_1", "tsk_1", map[string]any{"to_status": "done"})
			return err
		}},
		{name: "RecordHandoff", method: http.MethodPost, path: "/v1/projects/prj_1/tasks/tsk_1/handoffs", call: func(ctx context.Context, c *Client) error {
			_, err := c.RecordHandoff(ctx, "prj_1", "tsk_1", map[string]any{"summary": "s"})
			return err
		}},
		{name: "AddTimeEntry", method: http.MethodPost, path: "/v1/projects/prj_1/time-entries", call: func(ctx context.Context, c *Client) error {
			_, err := c.AddTimeEntry(ctx, "prj_1", map[string]any{"duration_seconds": 60})
			return err
		}},
		{name: "StartTimer", method: http.MethodPost, path: "/v1/projects/prj_1/timers/start", call: func(ctx context.Context, c *Client) error {
			_, err := c.StartTimer(ctx, "prj_1", map[string]any{})
			return err
		}},
		{name: "StopTimer", method: http.MethodPost, path: "/v1/projects/prj_1/timers/tim_1/stop", call: func(ctx context.Context, c *Client) error {
			_, err := c.StopTimer(ctx, "prj_1", "tim_1")
			return err
		}},
		{name: "ProjectStats", method: http.MethodGet, path: "/v1/projects/prj_1/stats", call: func(ctx context.Context, c *Client) error {
			_, err := c.ProjectStats(ctx, "prj_1")
			return err
		}},
		{name: "CreateInstruction", method: http.MethodPost, path: "/v1/instructions", call: func(ctx context.Context, c *Client) error {
			_, err := c.CreateInstruction(ctx, map[string]any{"scope": "org"})
			return err
		}},
		{name: "UpdateInstruction", method: http.MethodPut, path: "/v1/instructions/ins_1", call: func(ctx context.Context, c *Client) error {
			_, err := c.UpdateInstruction(ctx, "ins_1", map[string]any{"expected_version": 1})
			return err
		}},
		{name: "ListEffectiveInstructions", method: http.MethodGet, path: "/v1/instructions/effective", query: url.Values{"project_id": {"prj_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListEffectiveInstructions(ctx, url.Values{"project_id": {"prj_1"}})
			return err
		}},
		{name: "AckInstruction", method: http.MethodPost, path: "/v1/instructions/ins_1/ack", call: func(ctx context.Context, c *Client) error {
			_, err := c.AckInstruction(ctx, "ins_1")
			return err
		}},
		{name: "OpenConflict", method: http.MethodPost, path: "/v1/conflicts", call: func(ctx context.Context, c *Client) error {
			_, err := c.OpenConflict(ctx, map[string]any{"kind": "k"})
			return err
		}},
		{name: "ResolveConflict", method: http.MethodPost, path: "/v1/conflicts/cnf_1/resolve", call: func(ctx context.Context, c *Client) error {
			_, err := c.ResolveConflict(ctx, "cnf_1", map[string]any{"state": "s"})
			return err
		}},
		{name: "ListPendingConflicts", method: http.MethodGet, path: "/v1/conflicts", query: url.Values{"project_id": {"prj_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListPendingConflicts(ctx, url.Values{"project_id": {"prj_1"}})
			return err
		}},
		{name: "RequestConfirmation", method: http.MethodPost, path: "/v1/confirmations", call: func(ctx context.Context, c *Client) error {
			_, err := c.RequestConfirmation(ctx, map[string]any{"action_type": "a"})
			return err
		}},
		{name: "DecideConfirmation", method: http.MethodPost, path: "/v1/confirmations/cfm_1/decision", call: func(ctx context.Context, c *Client) error {
			_, err := c.DecideConfirmation(ctx, "cfm_1", map[string]any{"approve": true})
			return err
		}},
		{name: "ReviewConfirmation", method: http.MethodPost, path: "/v1/confirmations/cfm_1/review", call: func(ctx context.Context, c *Client) error {
			_, err := c.ReviewConfirmation(ctx, "cfm_1", map[string]any{"notes": "n"})
			return err
		}},
		{name: "ListReviewQueue", method: http.MethodGet, path: "/v1/confirmations/review-queue", query: url.Values{"project_id": {"prj_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListReviewQueue(ctx, url.Values{"project_id": {"prj_1"}})
			return err
		}},
		{name: "ListPendingConfirmations", method: http.MethodGet, path: "/v1/confirmations/pending", query: url.Values{"project_id": {"prj_1"}, "limit": {"20"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListPendingConfirmations(ctx, url.Values{"project_id": {"prj_1"}, "limit": {"20"}})
			return err
		}},
		{name: "RecordCapture", method: http.MethodPost, path: "/v1/projects/prj_1/captures", call: func(ctx context.Context, c *Client) error {
			_, err := c.RecordCapture(ctx, "prj_1", map[string]any{"source": "cli"})
			return err
		}},
		{name: "ListCaptures", method: http.MethodGet, path: "/v1/projects/prj_1/captures", call: func(ctx context.Context, c *Client) error {
			_, err := c.ListCaptures(ctx, "prj_1")
			return err
		}},
		{name: "RecordFeedback", method: http.MethodPost, path: "/v1/projects/prj_1/feedback", call: func(ctx context.Context, c *Client) error {
			_, err := c.RecordFeedback(ctx, "prj_1", map[string]any{"outcome": "accepted"})
			return err
		}},
		{name: "RecordMistake", method: http.MethodPost, path: "/v1/projects/prj_1/mistakes", call: func(ctx context.Context, c *Client) error {
			_, err := c.RecordMistake(ctx, "prj_1", map[string]any{"root_cause": "r"})
			return err
		}},
		{name: "UpdateMistakeStatus", method: http.MethodPatch, path: "/v1/mistakes/mst_1/status", call: func(ctx context.Context, c *Client) error {
			_, err := c.UpdateMistakeStatus(ctx, "mst_1", "resolved")
			return err
		}},
		{name: "ProposeLesson", method: http.MethodPost, path: "/v1/projects/prj_1/lessons", call: func(ctx context.Context, c *Client) error {
			_, err := c.ProposeLesson(ctx, "prj_1", map[string]any{"title": "t"})
			return err
		}},
		{name: "ReviewLesson", method: http.MethodPost, path: "/v1/lessons/les_1/review", call: func(ctx context.Context, c *Client) error {
			_, err := c.ReviewLesson(ctx, "les_1", map[string]any{"decision": "approve"})
			return err
		}},
		{name: "ListActiveLessons", method: http.MethodGet, path: "/v1/lessons/active", query: url.Values{"workspace_id": {"wsp_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListActiveLessons(ctx, url.Values{"workspace_id": {"wsp_1"}})
			return err
		}},
		{name: "ListProposedLessons", method: http.MethodGet, path: "/v1/lessons/proposed", query: url.Values{"project_id": {"prj_1"}}, call: func(ctx context.Context, c *Client) error {
			_, err := c.ListProposedLessons(ctx, url.Values{"project_id": {"prj_1"}})
			return err
		}},
		{name: "RetireLesson", method: http.MethodPost, path: "/v1/lessons/les_1/retire", call: func(ctx context.Context, c *Client) error {
			_, err := c.RetireLesson(ctx, "les_1", "note")
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan capturedRequest, 1)
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				ch <- capturedRequest{Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body}
				if tc.wantStatus == http.StatusNoContent {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.wantStatus != 0 {
					w.WriteHeader(tc.wantStatus)
				}
				_, _ = io.WriteString(w, responseBody)
			})
			cl, err := New(Config{BaseURL: srv.URL, Token: "test-token", BootstrapToken: "boot-token"})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := tc.call(context.Background(), cl); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			capReq := <-ch
			if capReq.Method != tc.method {
				t.Fatalf("method = %s, want %s", capReq.Method, tc.method)
			}
			if capReq.Path != tc.path {
				t.Fatalf("path = %s, want %s", capReq.Path, tc.path)
			}
			wantQuery := tc.query.Encode()
			if capReq.RawQuery != wantQuery {
				t.Fatalf("query = %q, want %q", capReq.RawQuery, wantQuery)
			}
			wantAuth := "Bearer test-token"
			if tc.bootstrap {
				wantAuth = "Bearer boot-token"
			}
			if got := capReq.Header.Get("Authorization"); got != wantAuth {
				t.Fatalf("Authorization = %q, want %q", got, wantAuth)
			}
			if got := capReq.Header.Get("X-Request-ID"); !id.Valid(id.PrefixRequest, got) {
				t.Fatalf("X-Request-ID = %q, want valid request id", got)
			}
			if strings.Contains(capReq.RawQuery, "token") || strings.Contains(capReq.Path, "test-token") {
				t.Fatalf("token leaked into URL: %s?%s", capReq.Path, capReq.RawQuery)
			}
		})
	}
}

func TestDoRejectsInvalidPathAndMarshalErrors(t *testing.T) {
	var called bool
	var mu sync.Mutex
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		called = true
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	cl, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "no-slash", nil, nil); err == nil {
		t.Fatalf("Do relative path succeeded, want error")
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "/v1/x?y=1", nil, nil); err == nil {
		t.Fatalf("Do path with query succeeded, want error")
	}
	if _, err := cl.Do(context.Background(), http.MethodPost, "/v1/x", nil, make(chan int)); err == nil {
		t.Fatalf("Do with unmarshalable body succeeded, want error")
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "/v1/x", nil, nil); err != nil {
		t.Fatalf("Do valid: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !called {
		t.Fatalf("expected only valid call to reach server")
	}
}

func TestJSONDecodeFailureOnSuccess(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `not json`)
	})
	cl, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := cl.Health(context.Background()); err == nil {
		t.Fatalf("Health accepted invalid JSON, want error")
	}
	raw, err := cl.Do(context.Background(), http.MethodGet, "/healthz", nil, nil)
	if err != nil {
		t.Fatalf("Do invalid JSON: %v", err)
	}
	if !bytes.Equal(raw, []byte("not json")) {
		t.Fatalf("Do raw = %q", raw)
	}
}

func TestGetListPaginatesTruncatedResponses(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("offset") {
		case "", "0":
			_, _ = io.WriteString(w, `{"workspaces":[{"id":"wsp_a"}],"limit":1,"offset":0,"truncated":true,"next_offset":1}`)
		case "1":
			_, _ = io.WriteString(w, `{"workspaces":[{"id":"wsp_b"}],"limit":1,"offset":1,"truncated":false}`)
		default:
			t.Errorf("unexpected offset query %q", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	items, err := cl.ListWorkspaces(context.Background(), url.Values{"limit": {"1"}})
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if len(items) != 2 || items[0]["id"] != "wsp_a" || items[1]["id"] != "wsp_b" {
		t.Fatalf("items = %#v, want both pages", items)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 || queries[0] != "limit=1" || queries[1] != "limit=1&offset=1" {
		t.Fatalf("queries = %#v, want limit=1 then limit=1&offset=1", queries)
	}
}

func TestGetListRejectsTruncatedPageWithoutNextOffset(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"workspaces":[{"id":"wsp_a"}],"truncated":true}`)
	})
	cl, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := cl.ListWorkspaces(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "next_offset") {
		t.Fatalf("ListWorkspaces truncated without next_offset err = %v, want next_offset error", err)
	}
}
