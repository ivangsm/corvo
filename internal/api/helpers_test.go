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
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
	"github.com/ivangsm/corvo/internal/work"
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
	failOrSkip := func(format string, args ...any) {
		if strings.TrimSpace(os.Getenv("CORVO_TEST_REQUIRE_SURREAL")) == "1" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		failOrSkip("invalid test SurrealDB URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		failOrSkip("test SurrealDB server at %s is unreachable: %v", rawURL, err)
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
	writer := events.NewWriter()
	retrievalSvc := retrieval.New(st, writer, nil)
	instructionsSvc := instructions.New(st, writer)
	learningSvc := learning.New(st, writer)
	opts := api.Options{
		Identity:       identity.New(st, writer),
		Memory:         memory.New(st, writer),
		Retrieval:      retrievalSvc,
		Work:           work.New(st, writer),
		Instructions:   instructionsSvc,
		Governance:     governance.New(st, writer),
		Learning:       learningSvc,
		Context:        contextpack.New(retrievalSvc, instructionsSvc, learningSvc),
		Store:          st,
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

func (e *testEnv) provisionOrg(orgName string) identity.BootstrapResult {
	e.t.Helper()
	rows := e.queryRows(`SELECT count() AS total FROM organization GROUP ALL;`, nil)
	total := 0
	if len(rows) > 0 {
		switch v := rows[0]["total"].(type) {
		case int:
			total = v
		case int64:
			total = int(v)
		case uint64:
			total = int(v)
		case float64:
			total = int(v)
		}
	}
	if total == 0 {
		res, _ := e.bootstrap(orgName, "Owner "+orgName, "owner@"+strings.ToLower(strings.ReplaceAll(orgName, " ", ""))+".example.com")
		return res
	}
	return e.directOrg(orgName)
}

func (e *testEnv) directOrg(orgName string) identity.BootstrapResult {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	orgID := mustTestID(e.t, id.PrefixOrganization)
	ownerID := mustTestID(e.t, id.PrefixPrincipal)
	tokenID := mustTestID(e.t, id.PrefixAPIToken)
	plain, tokenHash, tokenHint, err := auth.GenerateToken()
	if err != nil {
		e.t.Fatalf("GenerateToken: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	ownerName := "Owner " + orgName
	ownerEmail := "owner@" + strings.ToLower(strings.ReplaceAll(orgName, " ", "")) + ".example.com"
	if err := e.store.Tx(ctx, func(tx *store.Tx) error {
		if err := tx.Exec(ctx, `CREATE organization SET id = $id, name = $name;`, map[string]any{"id": orgID, "name": orgName}); err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE principal SET id = $id, org_id = $org_id, kind = 'human',
				display_name = $display_name, email = $email, role = 'owner', status = 'active';`,
			map[string]any{"id": ownerID, "org_id": orgID, "display_name": ownerName, "email": ownerEmail}); err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id,
				token_hash = $token_hash, token_hint = $token_hint, label = 'bootstrap', status = 'active';`,
			map[string]any{"id": tokenID, "org_id": orgID, "principal_id": ownerID, "token_hash": tokenHash, "token_hint": tokenHint}); err != nil {
			return err
		}
		_, err := events.NewWriter().RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: "bootstrap",
			ActorKind:        "system",
			Action:           "organization.bootstrap",
			ResourceType:     "organization",
			ResourceID:       orgID,
			Outcome:          "success",
			RequestID:        "req_direct_bootstrap_" + orgID,
			Metadata: map[string]any{
				"organization_id":    orgID,
				"organization_name":  orgName,
				"owner_principal_id": ownerID,
				"owner_kind":         "human",
				"owner_role":         "owner",
			},
			Outbox: &events.OutboxInput{
				EventType:  "organization.bootstrap",
				EntityType: "organization",
				EntityID:   orgID,
				Payload: map[string]any{
					"organization_id":    orgID,
					"owner_principal_id": ownerID,
				},
			},
		})
		return err
	}); err != nil {
		e.t.Fatalf("direct org fixture create: %v", err)
	}
	return identity.BootstrapResult{
		Organization: identity.Organization{ID: orgID, Name: orgName, CreatedAt: now, UpdatedAt: now},
		Owner:        identity.Principal{ID: ownerID, OrgID: orgID, Kind: "human", DisplayName: ownerName, Email: &ownerEmail, Role: "owner", Status: "active", CreatedAt: now, UpdatedAt: now},
		Token:        identity.IssuedToken{Plain: plain, Token: identity.TokenMetadata{ID: tokenID, OrgID: orgID, PrincipalID: ownerID, TokenHint: tokenHint, Label: "bootstrap", Status: "active", CreatedAt: now}},
	}
}

func mustTestID(t *testing.T, prefix string) string {
	t.Helper()
	value, err := id.New(prefix)
	if err != nil {
		t.Fatalf("id.New(%s): %v", prefix, err)
	}
	return value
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

type projectFixture struct {
	Org       identity.Organization
	Owner     identity.Principal
	Token     string
	Workspace identity.Workspace
	Project   identity.Project
}

func (e *testEnv) newProjectFixture(orgName string) projectFixture {
	e.t.Helper()
	boot := e.provisionOrg(orgName)
	token := boot.Token.Plain
	wsRec := e.doWithToken(http.MethodPost, "/v1/workspaces", token, map[string]any{"name": orgName + " WS"})
	if wsRec.Code != http.StatusCreated {
		e.t.Fatalf("create workspace status = %d; body=%s", wsRec.Code, wsRec.Body.String())
	}
	ws := decodeBody[identity.Workspace](e.t, wsRec)
	projectRec := e.doWithToken(http.MethodPost, "/v1/projects", token, map[string]any{
		"workspace_id": ws.ID,
		"name":         orgName + " Project",
	})
	if projectRec.Code != http.StatusCreated {
		e.t.Fatalf("create project status = %d; body=%s", projectRec.Code, projectRec.Body.String())
	}
	project := decodeBody[identity.Project](e.t, projectRec)
	return projectFixture{
		Org:       boot.Organization,
		Owner:     boot.Owner,
		Token:     token,
		Workspace: ws,
		Project:   project,
	}
}

func (e *testEnv) createHumanToken(ownerToken, displayName string) (identity.Principal, string) {
	e.t.Helper()
	return e.createHumanTokenWithRole(ownerToken, displayName, "member")
}

func (e *testEnv) createHumanTokenWithRole(ownerToken, displayName, role string) (identity.Principal, string) {
	e.t.Helper()
	body := map[string]any{
		"kind":         "human",
		"display_name": displayName,
	}
	if role != "" {
		body["role"] = role
	}
	rec := e.doWithToken(http.MethodPost, "/v1/principals", ownerToken, body)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create human status = %d; body=%s", rec.Code, rec.Body.String())
	}
	principal := decodeBody[createPrincipalResponse](e.t, rec).Principal
	issueRec := e.doWithToken(http.MethodPost, "/v1/principals/"+principal.ID+"/tokens", ownerToken, map[string]any{
		"label": "test",
	})
	if issueRec.Code != http.StatusCreated {
		e.t.Fatalf("issue token status = %d; body=%s", issueRec.Code, issueRec.Body.String())
	}
	issued := decodeBody[identity.IssuedToken](e.t, issueRec)
	return principal, issued.Plain
}

func (e *testEnv) queryRows(query string, vars map[string]any) []map[string]any {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.store.Query(ctx, query, vars)
	if err != nil {
		e.t.Fatalf("query failed: %v", err)
	}
	if res == nil || len(*res) == 0 {
		e.t.Fatalf("query returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		e.t.Fatalf("query statement error: %v", last.Error)
	}
	switch rows := last.Result.(type) {
	case nil:
		return nil
	case []any:
		out := make([]map[string]any, 0, len(rows))
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				e.t.Fatalf("unexpected row type %T", item)
			}
			out = append(out, row)
		}
		return out
	case []map[string]any:
		return rows
	default:
		e.t.Fatalf("unexpected result type %T", last.Result)
		return nil
	}
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, want, rec.Body.String())
	}
}

func decodeBodyAt[T any](t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) T {
	t.Helper()
	assertStatus(t, rec, wantStatus)
	return decodeBody[T](t, rec)
}
