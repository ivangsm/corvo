package web_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auditview"
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
	"github.com/ivangsm/corvo/internal/web"
	"github.com/ivangsm/corvo/internal/work"
)

const (
	defaultTestSurrealURL = "ws://127.0.0.1:18000"
	testSessionCookieName = "corvo_session"
	testBootstrapToken    = "corvo-web-bootstrap-test-token-0123456789abcdef"
	testDefaultSessionTTL = 12 * time.Hour
	testSurrealSchemaNS   = "corvo"
)

var testDBSeq atomic.Int64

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
	if len(name) > 40 {
		name = name[:40]
	}
	return fmt.Sprintf("corvo_web_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

type testClock struct {
	mu      sync.Mutex
	current time.Time
}

func newTestClock() *testClock {
	return &testClock{current: time.Now().UTC()}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = c.current.Add(d)
}

type webEnv struct {
	t          *testing.T
	ctx        context.Context
	handler    http.Handler
	store      *store.Store
	identity   *identity.Service
	memory     *memory.Service
	retrieval  *retrieval.Service
	work       *work.Service
	governance *governance.Service
	learning   *learning.Service
	audit      *auditview.Service
	logBuf     *bytes.Buffer
	clock      *testClock
	reqSeq     atomic.Int64
}

func newWebEnv(t *testing.T, configure func(*web.Deps)) *webEnv {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	t.Cleanup(cancel)
	st, err := store.Open(ctx, store.Config{
		URL:       rawURL,
		Username:  "root",
		Password:  "root",
		Namespace: testSurrealSchemaNS,
		Database:  uniqueDBName(t.Name()),
		PoolSize:  4,
	})
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.ApplyMigrations(ctx); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	writer := events.NewWriter()
	clock := newTestClock()
	env := &webEnv{
		t:          t,
		ctx:        ctx,
		store:      st,
		identity:   identity.New(st, writer),
		memory:     memory.New(st, writer),
		retrieval:  retrieval.New(st, writer, nil),
		work:       work.New(st, writer),
		governance: governance.New(st, writer),
		learning:   learning.New(st, writer),
		audit:      auditview.New(st),
		logBuf:     &logBuf,
		clock:      clock,
	}
	deps := web.Deps{
		Identity:   env.identity,
		Memory:     env.memory,
		Retrieval:  env.retrieval,
		Work:       env.work,
		Governance: env.governance,
		Learning:   env.learning,
		Audit:      env.audit,
		Now:        clock.Now,
	}
	if configure != nil {
		configure(&deps)
	}
	env.handler = api.New(api.Options{
		Identity:       env.identity,
		Memory:         env.memory,
		Retrieval:      env.retrieval,
		Work:           env.work,
		Governance:     env.governance,
		Learning:       env.learning,
		Store:          st,
		BootstrapToken: testBootstrapToken,
		Logger:         logger,
		Pinger:         st,
		Web:            web.New(deps),
	})
	return env
}

func (e *webEnv) meta() events.Meta {
	return events.Meta{RequestID: fmt.Sprintf("req_web_test_%d", e.reqSeq.Add(1))}
}

type orgFixture struct {
	Org       identity.Organization
	Owner     identity.Principal
	Token     string
	TokenID   string
	Workspace identity.Workspace
	Project   identity.Project
	Actor     events.Actor
}

func actorForPrincipal(p identity.Principal) events.Actor {
	return events.Actor{PrincipalID: p.ID, OrgID: p.OrgID, Kind: p.Kind, Role: p.Role}
}

func (e *webEnv) bootstrapOnly(orgName string) orgFixture {
	e.t.Helper()
	email := strings.ToLower(strings.ReplaceAll(orgName, " ", "")) + "@example.com"
	res, err := e.identity.Bootstrap(e.ctx, e.meta(), identity.BootstrapInput{
		OrganizationName: orgName,
		OwnerDisplayName: "Owner " + orgName,
		OwnerEmail:       email,
	})
	if err == nil {
		return orgFixture{
			Org:     res.Organization,
			Owner:   res.Owner,
			Token:   res.Token.Plain,
			TokenID: res.Token.Token.ID,
			Actor:   actorForPrincipal(res.Owner),
		}
	}
	if !apperr.IsCode(err, apperr.CodeConflict) {
		e.t.Fatalf("Bootstrap(%s): %v", orgName, err)
	}
	// Bootstrap is single-use; provision additional test organizations directly.
	orgID, err := id.New(id.PrefixOrganization)
	if err != nil {
		e.t.Fatalf("id organization: %v", err)
	}
	ownerID, err := id.New(id.PrefixPrincipal)
	if err != nil {
		e.t.Fatalf("id principal: %v", err)
	}
	tokenID, err := id.New(id.PrefixAPIToken)
	if err != nil {
		e.t.Fatalf("id token: %v", err)
	}
	plain, tokenHash, tokenHint, err := auth.GenerateToken()
	if err != nil {
		e.t.Fatalf("GenerateToken: %v", err)
	}
	displayName := "Owner " + orgName
	if err := e.store.Exec(e.ctx, `CREATE organization SET id = $id, name = $name;`, map[string]any{"id": orgID, "name": orgName}); err != nil {
		e.t.Fatalf("direct org create: %v", err)
	}
	if err := e.store.Exec(e.ctx,
		`CREATE principal SET id = $id, org_id = $org_id, kind = 'human',
			display_name = $display_name, email = $email, role = 'owner', status = 'active';`,
		map[string]any{"id": ownerID, "org_id": orgID, "display_name": displayName, "email": email}); err != nil {
		e.t.Fatalf("direct principal create: %v", err)
	}
	if err := e.store.Exec(e.ctx,
		`CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id,
			token_hash = $token_hash, token_hint = $token_hint, label = 'bootstrap', status = 'active';`,
		map[string]any{"id": tokenID, "org_id": orgID, "principal_id": ownerID, "token_hash": tokenHash, "token_hint": tokenHint}); err != nil {
		e.t.Fatalf("direct token create: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	owner := identity.Principal{ID: ownerID, OrgID: orgID, Kind: "human", DisplayName: displayName, Role: "owner", Status: "active", CreatedAt: now, UpdatedAt: now}
	return orgFixture{
		Org:     identity.Organization{ID: orgID, Name: orgName, CreatedAt: now, UpdatedAt: now},
		Owner:   owner,
		Token:   plain,
		TokenID: tokenID,
		Actor:   actorForPrincipal(owner),
	}
}

func (e *webEnv) bootstrapOrg(orgName string) orgFixture {
	e.t.Helper()
	fx := e.bootstrapOnly(orgName)
	ws, err := e.identity.CreateWorkspace(e.ctx, fx.Actor, e.meta(), fx.Org.ID, orgName+" WS")
	if err != nil {
		e.t.Fatalf("CreateWorkspace: %v", err)
	}
	project, err := e.identity.CreateProject(e.ctx, fx.Actor, e.meta(), fx.Org.ID, ws.ID, orgName+" Project", "")
	if err != nil {
		e.t.Fatalf("CreateProject: %v", err)
	}
	fx.Workspace = ws
	fx.Project = project
	return fx
}

func defaultWorkflowDefinition() work.WorkflowDefinition {
	return work.WorkflowDefinition{
		InitialState: "todo",
		States: []work.StateDef{
			{Name: "todo"},
			{Name: "doing"},
			{Name: "done"},
		},
		Transitions: []work.TransitionDef{
			{From: "todo", To: "doing"},
			{From: "doing", To: "done"},
		},
	}
}

func (e *webEnv) createWorkflow(fx orgFixture) work.Workflow {
	e.t.Helper()
	wf, err := e.work.CreateOrUpdateWorkflow(e.ctx, fx.Actor, e.meta(), fx.Org.ID, fx.Workspace.ID, fx.Project.ID, "Board Flow", defaultWorkflowDefinition())
	if err != nil {
		e.t.Fatalf("CreateOrUpdateWorkflow: %v", err)
	}
	return wf
}

func (e *webEnv) storeMemory(fx orgFixture, key, content string) memory.StoreResult {
	e.t.Helper()
	sum := sha256.Sum256([]byte(content))
	res, err := e.memory.Store(e.ctx, fx.Actor, e.meta(), memory.StoreInput{
		OrgID:             fx.Org.ID,
		WorkspaceID:       fx.Workspace.ID,
		ProjectID:         fx.Project.ID,
		Key:               key,
		Content:           content,
		Digest:            "sha256:" + hex.EncodeToString(sum[:]),
		Rationale:         "seed memory",
		AuthorPrincipalID: fx.Actor.PrincipalID,
		AuthorKind:        fx.Actor.Kind,
	})
	if err != nil {
		e.t.Fatalf("Store memory %q: %v", key, err)
	}
	return res
}

func (e *webEnv) createTask(fx orgFixture, title string, priority int) work.Task {
	e.t.Helper()
	task, err := e.work.CreateTask(e.ctx, fx.Actor, e.meta(), work.CreateTaskInput{
		OrgID:       fx.Org.ID,
		WorkspaceID: fx.Workspace.ID,
		ProjectID:   fx.Project.ID,
		Title:       title,
		Priority:    priority,
	})
	if err != nil {
		e.t.Fatalf("CreateTask: %v", err)
	}
	return task
}

func (e *webEnv) openConflict(fx orgFixture, requester identity.Principal, kind string) governance.ConflictRecord {
	e.t.Helper()
	actor := events.Actor{PrincipalID: requester.ID, OrgID: requester.OrgID, Kind: requester.Kind, Role: requester.Role}
	rec, err := e.governance.OpenConflict(e.ctx, actor, e.meta(), governance.OpenConflictInput{
		OrgID:       fx.Org.ID,
		WorkspaceID: fx.Workspace.ID,
		ProjectID:   fx.Project.ID,
		Kind:        kind,
		Scope:       "project",
		Contenders: []governance.ConflictContender{
			{Source: "memory:release-policy", Scope: "project", Author: "agent:scout", Consequence: "deploy friday"},
			{Source: "instruction:release-policy", Scope: "project", Author: "human:ada", Consequence: "deploy monday"},
		},
		RequesterPrincipalID: requester.ID,
		RequesterKind:        requester.Kind,
		Automated:            false,
		PolicyFloorApplied:   "",
	})
	if err != nil {
		e.t.Fatalf("OpenConflict: %v", err)
	}
	return rec
}

func (e *webEnv) requestAction(fx orgFixture, requester identity.Principal, actionType, mode string) governance.ConfirmationRecord {
	e.t.Helper()
	actor := events.Actor{PrincipalID: requester.ID, OrgID: requester.OrgID, Kind: requester.Kind, Role: requester.Role}
	rec, err := e.governance.RequestDestructiveAction(e.ctx, actor, e.meta(), governance.RequestDestructiveInput{
		OrgID:                fx.Org.ID,
		WorkspaceID:          fx.Workspace.ID,
		ProjectID:            fx.Project.ID,
		ActionType:           actionType,
		ActionDigest:         "sha256:abcdef0123456789",
		TargetType:           "file",
		TargetID:             "docs/legacy.md",
		TargetVersion:        "v3",
		RequesterPrincipalID: requester.ID,
		RequesterKind:        requester.Kind,
		ExecutionMode:        mode,
		ModeSource:           "declared",
	})
	if err != nil {
		e.t.Fatalf("RequestDestructiveAction: %v", err)
	}
	return rec
}

func (e *webEnv) proposeLesson(fx orgFixture, title string) learning.Lesson {
	e.t.Helper()
	return e.proposeLessonAs(fx, fx.Owner, title)
}

func (e *webEnv) proposeLessonAs(fx orgFixture, requester identity.Principal, title string) learning.Lesson {
	e.t.Helper()
	actor := events.Actor{PrincipalID: requester.ID, OrgID: requester.OrgID, Kind: requester.Kind, Role: requester.Role}
	lesson, err := e.learning.ProposeLesson(e.ctx, actor, e.meta(), learning.ProposeLessonInput{
		OrgID:       fx.Org.ID,
		WorkspaceID: fx.Workspace.ID,
		ProjectID:   fx.Project.ID,
		Title:       title,
		Rule:        "Rule for " + title,
		Condition:   "When testing " + title,
		Evidence:    []string{"cap_evidence_1"},
	})
	if err != nil {
		e.t.Fatalf("ProposeLesson: %v", err)
	}
	return lesson
}

func (e *webEnv) createAgent(fx orgFixture, name string) identity.Principal {
	e.t.Helper()
	return e.createAgentWithMode(fx, name, agentmeta.ModeInteractive)
}

func (e *webEnv) createTurboAgent(fx orgFixture, name string) identity.Principal {
	e.t.Helper()
	return e.createAgentWithMode(fx, name, agentmeta.ModeTurbo)
}

func (e *webEnv) createAgentWithMode(fx orgFixture, name string, mode agentmeta.ExecutionMode) identity.Principal {
	e.t.Helper()
	principal, _, err := e.identity.CreateAgentPrincipal(e.ctx, fx.Actor, e.meta(), fx.Org.ID, name, "", agentmeta.AgentParameters{
		Provider:      "anthropic",
		Model:         "claude",
		ExecutionMode: mode,
	})
	if err != nil {
		e.t.Fatalf("CreateAgentPrincipal: %v", err)
	}
	return principal
}

type testClient struct {
	t             *testing.T
	env           *webEnv
	cookieValue   string
	lastSetCookie *http.Cookie
	csrf          string
}

func newClient(env *webEnv) *testClient {
	return &testClient{t: env.t, env: env}
}

func (c *testClient) do(method, target string, form url.Values) *httptest.ResponseRecorder {
	c.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, target, body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if c.cookieValue != "" {
		req.AddCookie(&http.Cookie{Name: testSessionCookieName, Value: c.cookieValue})
	}
	rec := httptest.NewRecorder()
	c.env.handler.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name != testSessionCookieName {
			continue
		}
		c.lastSetCookie = ck
		if ck.MaxAge < 0 || ck.Value == "" {
			c.cookieValue = ""
		} else {
			c.cookieValue = ck.Value
		}
	}
	return rec
}

func cloneValues(values url.Values) url.Values {
	out := make(url.Values, len(values)+1)
	for k, v := range values {
		cp := make([]string, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func (c *testClient) post(target string, values url.Values) *httptest.ResponseRecorder {
	c.t.Helper()
	form := cloneValues(values)
	if _, present := form["_csrf"]; !present && c.csrf != "" {
		form.Set("_csrf", c.csrf)
	}
	return c.do(http.MethodPost, target, form)
}

func (c *testClient) get(target string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.do(http.MethodGet, target, nil)
}

func (c *testClient) loginRaw(token string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.do(http.MethodPost, "/login", url.Values{"token": {token}})
}

func (c *testClient) fetchCSRF() {
	c.t.Helper()
	rec := c.do(http.MethodGet, "/panel", nil)
	assertStatus(c.t, rec, http.StatusOK)
	c.csrf = extractCSRF(c.t, rec.Body.String())
}

func (c *testClient) mustLogin(token string) {
	c.t.Helper()
	rec := c.loginRaw(token)
	assertStatus(c.t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/panel" {
		c.t.Fatalf("login redirect Location = %q, want /panel", loc)
	}
	c.fetchCSRF()
}

func (c *testClient) follow(rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	c.t.Helper()
	if rec.Code != http.StatusSeeOther {
		c.t.Fatalf("expected 303 redirect, got %d: %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	if loc == "" {
		c.t.Fatalf("303 redirect missing Location header")
	}
	return c.do(http.MethodGet, loc, nil)
}

var csrfPattern = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)

func extractCSRF(t *testing.T, body string) string {
	t.Helper()
	m := csrfPattern.FindStringSubmatch(body)
	if len(m) != 2 || m[1] == "" {
		t.Fatalf("could not extract _csrf from body:\n%s", body)
	}
	return m[1]
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, want, rec.Body.String())
	}
}

func assertContains(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("body does not contain %q; status=%d body=%s", want, rec.Code, rec.Body.String())
	}
}

func assertNotContains(t *testing.T, rec *httptest.ResponseRecorder, unwanted string) {
	t.Helper()
	if strings.Contains(rec.Body.String(), unwanted) {
		t.Fatalf("body unexpectedly contains %q; status=%d body=%s", unwanted, rec.Code, rec.Body.String())
	}
}

func assertHTML(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	ct := rec.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
}

func decodeJSONBody(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode JSON body: %v; body=%s", err, string(raw))
	}
}
