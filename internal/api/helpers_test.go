package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/store"
)

const (
	defaultTestSurrealURL = "ws://127.0.0.1:18000"
	defaultBootstrapToken = "corvo-bootstrap-test-token-0123456789abcdef"
)

var testDBSeq atomic.Int64

type testEnv struct {
	t              *testing.T
	handler        http.Handler
	store          *store.Store
	logBuf         *bytes.Buffer
	bootstrapToken string
}

type errorEnvelope struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details"`
	Retryable bool           `json:"retryable"`
	RequestID string         `json:"request_id"`
}

func testSurrealURL() string {
	if value := strings.TrimSpace(os.Getenv("CORVO_TEST_SURREAL_URL")); value != "" {
		return value
	}
	return defaultTestSurrealURL
}

func requireTestServer(t *testing.T, rawURL string) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		t.Skipf("invalid test SurrealDB URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Skipf("test SurrealDB server at %s is unreachable: %v", rawURL, err)
	}
	_ = conn.Close()
}

func uniqueDBName(testName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(testName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "_")
	if len(name) > 48 {
		name = name[:48]
	}
	return fmt.Sprintf("corvo_api_test_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

func newTestEnv(t *testing.T, configure func(*api.Options)) *testEnv {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := store.Open(ctx, store.Config{
		URL:       rawURL,
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  uniqueDBName(t.Name()),
		PoolSize:  4,
	})
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	if err := st.ApplyMigrations(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	opts := api.Options{
		Identity:       identity.New(st, events.NewWriter()),
		BootstrapToken: defaultBootstrapToken,
		Logger:         logger,
		Pinger:         st,
	}
	if configure != nil {
		configure(&opts)
	}
	return &testEnv{
		t:              t,
		handler:        api.New(opts),
		store:          st,
		logBuf:         &logBuf,
		bootstrapToken: opts.BootstrapToken,
	}
}

func (e *testEnv) do(method, target string, headers map[string]string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	raw := marshalBody(e.t, body)
	var reader *bytes.Reader
	if raw != nil {
		reader = bytes.NewReader(raw)
	}
	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, target, reader)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) doWithToken(method, target, token string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	headers := make(map[string]string)
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return e.do(method, target, headers, body)
}

func (e *testEnv) doJSON(method, target, token string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doWithToken(method, target, token, body)
}

func marshalBody(t *testing.T, body any) []byte {
	t.Helper()
	switch v := body.(type) {
	case nil:
		return nil
	case []byte:
		return v
	case string:
		return []byte(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		return raw
	}
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response body: %v; status=%d body=%q", err, rec.Code, rec.Body.String())
	}
	return out
}

func assertError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode, wantRequestID string) errorPayload {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json; body=%s", ct, rec.Body.String())
	}
	env := decodeBody[errorEnvelope](t, rec)
	if env.Error.Code != wantCode {
		t.Fatalf("error code = %q, want %q; body=%s", env.Error.Code, wantCode, rec.Body.String())
	}
	if env.Error.Message == "" {
		t.Fatalf("error message is empty")
	}
	headerRID := rec.Header().Get("X-Request-ID")
	if headerRID == "" {
		t.Fatalf("missing X-Request-ID response header")
	}
	if env.Error.RequestID != headerRID {
		t.Fatalf("error request_id = %q, header = %q", env.Error.RequestID, headerRID)
	}
	if wantRequestID != "" && headerRID != wantRequestID {
		t.Fatalf("request id = %q, want %q", headerRID, wantRequestID)
	}
	return env.Error
}

func (e *testEnv) bootstrap(orgName, ownerName, ownerEmail string) (identity.BootstrapResult, *httptest.ResponseRecorder) {
	e.t.Helper()
	rec := e.doWithToken(http.MethodPost, "/v1/bootstrap", e.bootstrapToken, map[string]any{
		"organization_name":  orgName,
		"owner_display_name": ownerName,
		"owner_email":        ownerEmail,
	})
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("bootstrap status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	return decodeBody[identity.BootstrapResult](e.t, rec), rec
}

func (e *testEnv) auditRequestIDs(action string) []string {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.store.Query(ctx, `SELECT request_id FROM audit_event WHERE action = $action;`, map[string]any{"action": action})
	if err != nil {
		e.t.Fatalf("query audit_event: %v", err)
	}
	if res == nil || len(*res) == 0 {
		e.t.Fatalf("query audit_event returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		e.t.Fatalf("query audit_event statement error: %v", last.Error)
	}
	var ids []string
	switch rows := last.Result.(type) {
	case nil:
	case []any:
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				e.t.Fatalf("unexpected audit row type %T", item)
			}
			id, _ := row["request_id"].(string)
			ids = append(ids, id)
		}
	case []map[string]any:
		for _, row := range rows {
			id, _ := row["request_id"].(string)
			ids = append(ids, id)
		}
	default:
		e.t.Fatalf("unexpected audit result type %T", last.Result)
	}
	return ids
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
