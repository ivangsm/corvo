package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/identity"
)

type meResponse struct {
	Principal    identity.Principal     `json:"principal"`
	AgentProfile *identity.AgentProfile `json:"agent_profile"`
	Token        identity.TokenMetadata `json:"token"`
}

type createPrincipalResponse struct {
	Principal    identity.Principal     `json:"principal"`
	AgentProfile *identity.AgentProfile `json:"agent_profile"`
}

type listProjectsResponse struct {
	Projects []identity.Project `json:"projects"`
}

func authHeaders(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestBootstrapRequiresToken(t *testing.T) {
	env := newTestEnv(t, nil)
	validBody := []byte(`{"organization_name":"Acme","owner_display_name":"Ada","owner_email":"ada@example.com"}`)

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{"missing", map[string]string{"X-Request-ID": "req-boot-missing"}},
		{"wrong token", map[string]string{"Authorization": "Bearer wrong-token", "X-Request-ID": "req-boot-wrong"}},
		{"non bearer", map[string]string{"Authorization": "Basic Zm9vOmJhcg==", "X-Request-ID": "req-boot-basic"}},
		{"scheme only", map[string]string{"Authorization": "Bearer", "X-Request-ID": "req-boot-bare"}},
		{"scheme space", map[string]string{"Authorization": "Bearer ", "X-Request-ID": "req-boot-space"}},
		{"double space", map[string]string{"Authorization": "Bearer  " + env.bootstrapToken, "X-Request-ID": "req-boot-double"}},
		{"extra segment", map[string]string{"Authorization": "Bearer " + env.bootstrapToken + " extra", "X-Request-ID": "req-boot-extra"}},
		{"lowercase scheme", map[string]string{"Authorization": "bearer " + env.bootstrapToken, "X-Request-ID": "req-boot-lower"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPost, "/v1/bootstrap", tc.headers, validBody)
			payload := assertError(t, rec, http.StatusUnauthorized, "unauthenticated", tc.headers["X-Request-ID"])
			if strings.Contains(rec.Body.String(), env.bootstrapToken) {
				t.Fatalf("response leaked bootstrap token: %s", rec.Body.String())
			}
			if payload.Retryable {
				t.Fatalf("retryable = true, want false")
			}
		})
	}

	t.Run("empty configured token fails closed", func(t *testing.T) {
		disabled := newTestEnv(t, func(opts *api.Options) { opts.BootstrapToken = "" })
		for _, token := range []string{"", defaultBootstrapToken} {
			headers := map[string]string{"X-Request-ID": "req-boot-disabled"}
			if token != "" {
				headers["Authorization"] = "Bearer " + token
			}
			rec := disabled.do(http.MethodPost, "/v1/bootstrap", headers, validBody)
			assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "req-boot-disabled")
		}
	})

	t.Run("nil identity fails closed", func(t *testing.T) {
		noIdentity := newTestEnv(t, func(opts *api.Options) { opts.Identity = nil })
		rec := noIdentity.do(http.MethodPost, "/v1/bootstrap",
			map[string]string{"Authorization": "Bearer " + noIdentity.bootstrapToken},
			validBody)
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	})
}

func TestBootstrapSuccessAndMe(t *testing.T) {
	env := newTestEnv(t, nil)
	body := []byte(`{"organization_name":"Acme Corp","owner_display_name":"Ada Lovelace","owner_email":"ada@example.com"}`)
	rec := env.do(http.MethodPost, "/v1/bootstrap", map[string]string{
		"Authorization": "Bearer " + env.bootstrapToken,
		"X-Request-ID":  "req-bootstrap-1",
	}, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Request-ID") != "req-bootstrap-1" {
		t.Fatalf("request id header = %q", rec.Header().Get("X-Request-ID"))
	}
	result := decodeBody[identity.BootstrapResult](t, rec)
	if result.Organization.Name != "Acme Corp" || !id.Valid(id.PrefixOrganization, result.Organization.ID) {
		t.Fatalf("unexpected organization: %+v", result.Organization)
	}
	if result.Owner.OrgID != result.Organization.ID || result.Owner.Kind != "human" ||
		result.Owner.Role != "owner" || result.Owner.Status != "active" ||
		result.Owner.DisplayName != "Ada Lovelace" {
		t.Fatalf("unexpected owner: %+v", result.Owner)
	}
	if result.Owner.Email == nil || *result.Owner.Email != "ada@example.com" {
		t.Fatalf("owner email = %v", result.Owner.Email)
	}
	if !auth.ValidTokenShape(result.Token.Plain) {
		t.Fatalf("bootstrap plain token has invalid shape: %q", result.Token.Plain)
	}
	if result.Token.Token.OrgID != result.Organization.ID || result.Token.Token.PrincipalID != result.Owner.ID {
		t.Fatalf("unexpected bootstrap token metadata: %+v", result.Token.Token)
	}
	if result.Token.Token.Label != "bootstrap" || result.Token.Token.Status != "active" {
		t.Fatalf("unexpected bootstrap token label/status: %+v", result.Token.Token)
	}
	if result.Organization.CreatedAt == "" || result.Organization.UpdatedAt == "" ||
		result.Owner.CreatedAt == "" || result.Token.Token.CreatedAt == "" {
		t.Fatalf("missing timestamps in bootstrap response: %s", rec.Body.String())
	}
	if strings.Count(rec.Body.String(), result.Token.Plain) != 1 {
		t.Fatalf("plaintext token should appear exactly once; body=%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "token_hash") {
		t.Fatalf("response leaked token_hash: %s", rec.Body.String())
	}
	if ids := env.auditRequestIDs("organization.bootstrap"); !containsString(ids, "req-bootstrap-1") {
		t.Fatalf("audit events request ids = %v, want req-bootstrap-1", ids)
	}

	meRec := env.do(http.MethodGet, "/v1/me", authHeaders(result.Token.Plain), nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/me status = %d, want 200; body=%s", meRec.Code, meRec.Body.String())
	}
	if meRec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("missing request id on /v1/me")
	}
	if strings.Contains(meRec.Body.String(), "token_hash") || strings.Contains(meRec.Body.String(), result.Token.Plain) {
		t.Fatalf("/v1/me leaked token details: %s", meRec.Body.String())
	}
	me := decodeBody[meResponse](t, meRec)
	if me.Principal.ID != result.Owner.ID || me.Principal.Kind != "human" || me.Principal.OrgID != result.Organization.ID {
		t.Fatalf("unexpected /v1/me principal: %+v", me.Principal)
	}
	if me.AgentProfile != nil {
		t.Fatalf("human /v1/me returned agent profile: %+v", me.AgentProfile)
	}
	if me.Token.ID != result.Token.Token.ID || me.Token.PrincipalID != result.Owner.ID {
		t.Fatalf("unexpected /v1/me token: %+v", me.Token)
	}

	health := env.do(http.MethodGet, "/healthz", nil, nil)
	if health.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d", health.Code)
	}
	ready := env.do(http.MethodGet, "/readyz", nil, nil)
	if ready.Code != http.StatusOK {
		t.Fatalf("/readyz status = %d; body=%s", ready.Code, ready.Body.String())
	}
}

func TestAuthRejectsInvalidTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme", "Ada", "ada@example.com")

	unknown, _, _, err := auth.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{"missing", map[string]string{"X-Request-ID": "req-auth-missing"}},
		{"empty bearer", map[string]string{"Authorization": "Bearer ", "X-Request-ID": "req-auth-empty"}},
		{"scheme only", map[string]string{"Authorization": "Bearer", "X-Request-ID": "req-auth-bare"}},
		{"double space", map[string]string{"Authorization": "Bearer  " + boot.Token.Plain, "X-Request-ID": "req-auth-double"}},
		{"extra segment", map[string]string{"Authorization": "Bearer " + boot.Token.Plain + " extra", "X-Request-ID": "req-auth-extra"}},
		{"non bearer", map[string]string{"Authorization": "Basic " + boot.Token.Plain, "X-Request-ID": "req-auth-basic"}},
		{"lowercase scheme", map[string]string{"Authorization": "bearer " + boot.Token.Plain, "X-Request-ID": "req-auth-lower"}},
		{"garbage token", map[string]string{"Authorization": "Bearer not-a-token", "X-Request-ID": "req-auth-garbage"}},
		{"unknown token", map[string]string{"Authorization": "Bearer " + unknown, "X-Request-ID": "req-auth-unknown"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodGet, "/v1/me", tc.headers, nil)
			assertError(t, rec, http.StatusUnauthorized, "unauthenticated", tc.headers["X-Request-ID"])
			if strings.Contains(rec.Body.String(), unknown) || strings.Contains(rec.Body.String(), boot.Token.Plain) {
				t.Fatalf("response leaked token: %s", rec.Body.String())
			}
		})
	}

	t.Run("multiple authorization headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/me", nil)
		req.Header.Add("Authorization", "Bearer "+boot.Token.Plain)
		req.Header.Add("Authorization", "Bearer "+unknown)
		req.Header.Set("X-Request-ID", "req-auth-multi")
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "req-auth-multi")
	})

	t.Run("invalid or expired token message is generic", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/me", map[string]string{
			"Authorization": "Bearer " + unknown,
			"X-Request-ID":  "req-auth-generic",
		}, nil)
		payload := assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "req-auth-generic")
		if payload.Message != "invalid or expired token" {
			t.Fatalf("message = %q, want generic invalid or expired token", payload.Message)
		}
	})
}

func TestWorkspaceProjectFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme", "Ada", "ada@example.com")
	token := boot.Token.Plain
	orgID := boot.Organization.ID

	wsRec := env.do(http.MethodPost, "/v1/workspaces", map[string]string{
		"Authorization": "Bearer " + token,
		"X-Request-ID":  "req-ws-1",
	}, []byte(`{"name":"  Core  "}`))
	if wsRec.Code != http.StatusCreated {
		t.Fatalf("create workspace status = %d; body=%s", wsRec.Code, wsRec.Body.String())
	}
	if wsRec.Header().Get("X-Request-ID") != "req-ws-1" {
		t.Fatalf("request id = %q", wsRec.Header().Get("X-Request-ID"))
	}
	ws1 := decodeBody[identity.Workspace](t, wsRec)
	if ws1.Name != "Core" || ws1.OrgID != orgID || !id.Valid(id.PrefixWorkspace, ws1.ID) {
		t.Fatalf("unexpected workspace: %+v", ws1)
	}
	if ws1.CreatedAt == "" || ws1.UpdatedAt == "" {
		t.Fatalf("workspace missing timestamps: %+v", ws1)
	}
	if ids := env.auditRequestIDs("workspace.create"); !containsString(ids, "req-ws-1") {
		t.Fatalf("audit events request ids = %v, want req-ws-1", ids)
	}

	ws2 := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(token), []byte(`{"name":"Other"}`)))
	ws3 := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(token), []byte(`{"name":"Empty"}`)))

	p1Rec := env.do(http.MethodPost, "/v1/projects", map[string]string{
		"Authorization": "Bearer " + token,
		"X-Request-ID":  "req-project-1",
	}, marshalBody(t, map[string]any{
		"workspace_id": ws1.ID,
		"name":         "  Main Project ",
		"description":  "  Primary workspace project  ",
	}))
	if p1Rec.Code != http.StatusCreated {
		t.Fatalf("create project status = %d; body=%s", p1Rec.Code, p1Rec.Body.String())
	}
	if p1Rec.Header().Get("X-Request-ID") != "req-project-1" {
		t.Fatalf("request id = %q", p1Rec.Header().Get("X-Request-ID"))
	}
	p1 := decodeBody[identity.Project](t, p1Rec)
	if p1.Name != "Main Project" || p1.OrgID != orgID || p1.WorkspaceID != ws1.ID || !id.Valid(id.PrefixProject, p1.ID) {
		t.Fatalf("unexpected project: %+v", p1)
	}
	if p1.Description == nil || *p1.Description != "Primary workspace project" {
		t.Fatalf("project description = %v", p1.Description)
	}
	if ids := env.auditRequestIDs("project.create"); !containsString(ids, "req-project-1") {
		t.Fatalf("audit events request ids = %v, want req-project-1", ids)
	}

	p2 := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(token), map[string]any{
		"workspace_id": ws2.ID,
		"name":         "Second Project",
	}))
	if p2.Description != nil {
		t.Fatalf("project without description = %v, want nil", p2.Description)
	}
	p3 := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(token), map[string]any{
		"workspace_id": ws1.ID,
		"name":         "Third Project",
	}))

	allRec := env.do(http.MethodGet, "/v1/projects", authHeaders(token), nil)
	if allRec.Code != http.StatusOK {
		t.Fatalf("list projects status = %d; body=%s", allRec.Code, allRec.Body.String())
	}
	all := decodeBody[listProjectsResponse](t, allRec)
	if len(all.Projects) != 3 {
		t.Fatalf("list all projects = %d, want 3: %+v", len(all.Projects), all.Projects)
	}
	for _, p := range all.Projects {
		if p.OrgID != orgID {
			t.Fatalf("listed project from wrong org: %+v", p)
		}
	}
	listed := map[string]bool{}
	for _, p := range all.Projects {
		listed[p.ID] = true
	}
	if !listed[p1.ID] || !listed[p2.ID] || !listed[p3.ID] {
		t.Fatalf("listed project ids = %v", listed)
	}

	scopedRec := env.do(http.MethodGet, "/v1/projects?workspace_id="+ws1.ID, authHeaders(token), nil)
	if scopedRec.Code != http.StatusOK {
		t.Fatalf("list scoped status = %d; body=%s", scopedRec.Code, scopedRec.Body.String())
	}
	scoped := decodeBody[listProjectsResponse](t, scopedRec)
	if len(scoped.Projects) != 2 {
		t.Fatalf("scoped projects = %d, want 2: %+v", len(scoped.Projects), scoped.Projects)
	}
	for _, p := range scoped.Projects {
		if p.WorkspaceID != ws1.ID {
			t.Fatalf("scoped list returned project from another workspace: %+v", p)
		}
		if p.ID == p2.ID {
			t.Fatalf("scoped list leaked project %s", p2.ID)
		}
	}

	emptyRec := env.do(http.MethodGet, "/v1/projects?workspace_id="+ws3.ID, authHeaders(token), nil)
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("empty workspace list status = %d; body=%s", emptyRec.Code, emptyRec.Body.String())
	}
	empty := decodeBody[listProjectsResponse](t, emptyRec)
	if empty.Projects == nil || len(empty.Projects) != 0 {
		t.Fatalf("empty workspace projects = %#v, want non-nil empty", empty.Projects)
	}
	if !strings.Contains(emptyRec.Body.String(), `"projects":[]`) {
		t.Fatalf("empty list should serialize as []: %s", emptyRec.Body.String())
	}

	t.Run("invalid input returns error envelope", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/workspaces", authHeaders(token), []byte(`{"name":"   "}`))
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		rec = env.do(http.MethodPost, "/v1/projects", authHeaders(token), map[string]any{
			"workspace_id": "wsp_00000000000000000000000000000000",
			"name":         "Orphan",
		})
		assertError(t, rec, http.StatusNotFound, "not_found", "")
		rec = env.do(http.MethodGet, "/v1/projects?workspace_id=wsp_00000000000000000000000000000000", authHeaders(token), nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})
}

func TestPrincipalsAndTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme", "Ada", "ada@example.com")
	ownerToken := boot.Token.Plain
	orgID := boot.Organization.ID

	humanRec := env.do(http.MethodPost, "/v1/principals", authHeaders(ownerToken), map[string]any{
		"kind":         "human",
		"display_name": "  Grace Hopper  ",
		"email":        " grace@example.com ",
		"role":         "member",
	})
	if humanRec.Code != http.StatusCreated {
		t.Fatalf("create human status = %d; body=%s", humanRec.Code, humanRec.Body.String())
	}
	humanResp := decodeBody[createPrincipalResponse](t, humanRec)
	if humanResp.AgentProfile != nil {
		t.Fatalf("human principal returned agent_profile: %+v", humanResp.AgentProfile)
	}
	human := humanResp.Principal
	if human.Kind != "human" || human.OrgID != orgID || human.DisplayName != "Grace Hopper" ||
		human.Role != "member" || !id.Valid(id.PrefixPrincipal, human.ID) {
		t.Fatalf("unexpected human principal: %+v", human)
	}
	if human.Email == nil || *human.Email != "grace@example.com" {
		t.Fatalf("human email = %v", human.Email)
	}

	agentRec := env.do(http.MethodPost, "/v1/principals", authHeaders(ownerToken), map[string]any{
		"kind":         "agent",
		"display_name": "  Worker One ",
		"role":         "automation",
		"agent_parameters": map[string]any{
			"provider":           "  Anthropic ",
			"model":              " claude-sonnet-4 ",
			"model_version":      " 20260101 ",
			"reasoning_mode":     " extended ",
			"reasoning_effort":   " high ",
			"temperature":        0.2,
			"top_p":              0.95,
			"harness":            " claude-code ",
			"harness_version":    " 1.2.3 ",
			"client_version":     " 0.9.0 ",
			"prompt_template_id": " pt-1 ",
			"session_id":         " sess-1 ",
			"run_id":             " run-1 ",
			"execution_mode":     " TURBO ",
			"metadata":           map[string]string{"region": "us-east"},
		},
	})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d; body=%s", agentRec.Code, agentRec.Body.String())
	}
	agentResp := decodeBody[createPrincipalResponse](t, agentRec)
	if agentResp.Principal.Kind != "agent" || agentResp.Principal.OrgID != orgID ||
		agentResp.Principal.DisplayName != "Worker One" || agentResp.Principal.Role != "automation" {
		t.Fatalf("unexpected agent principal: %+v", agentResp.Principal)
	}
	agent := agentResp.Principal
	profile := agentResp.AgentProfile
	if profile == nil {
		t.Fatalf("agent response missing agent_profile")
	}
	if !id.Valid(id.PrefixAgentProfile, profile.ID) || profile.PrincipalID != agent.ID || profile.OrgID != orgID {
		t.Fatalf("unexpected agent profile ids: %+v", profile)
	}
	if profile.Provider != "Anthropic" || profile.Model != "claude-sonnet-4" {
		t.Fatalf("agent provider/model not normalized: %+v", profile)
	}
	if profile.ModelVersion == nil || *profile.ModelVersion != "20260101" ||
		profile.ReasoningMode == nil || *profile.ReasoningMode != "extended" ||
		profile.ReasoningEffort == nil || *profile.ReasoningEffort != "high" ||
		profile.Harness == nil || *profile.Harness != "claude-code" ||
		profile.HarnessVersion == nil || *profile.HarnessVersion != "1.2.3" ||
		profile.ClientVersion == nil || *profile.ClientVersion != "0.9.0" ||
		profile.ExecutionMode == nil || *profile.ExecutionMode != "turbo" {
		t.Fatalf("agent profile fields not normalized: %+v", profile)
	}
	if profile.ParametersJSON == nil {
		t.Fatalf("agent profile missing parameters_json")
	}
	var metadata map[string]string
	if err := json.Unmarshal([]byte(*profile.ParametersJSON), &metadata); err != nil {
		t.Fatalf("decode parameters_json: %v; raw=%q", err, *profile.ParametersJSON)
	}
	if metadata["region"] != "us-east" {
		t.Fatalf("parameters_json metadata = %v", metadata)
	}

	future := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
	expiresText := future.Format(time.RFC3339Nano)
	issueRec := env.do(http.MethodPost, "/v1/principals/"+human.ID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label":      "  laptop ",
		"expires_at": expiresText,
	})
	if issueRec.Code != http.StatusCreated {
		t.Fatalf("issue token status = %d; body=%s", issueRec.Code, issueRec.Body.String())
	}
	if strings.Contains(issueRec.Body.String(), "token_hash") {
		t.Fatalf("issue token response leaked token_hash: %s", issueRec.Body.String())
	}
	issued := decodeBody[identity.IssuedToken](t, issueRec)
	if !auth.ValidTokenShape(issued.Plain) {
		t.Fatalf("issued plain token has invalid shape: %q", issued.Plain)
	}
	if !id.Valid(id.PrefixAPIToken, issued.Token.ID) || issued.Token.PrincipalID != human.ID ||
		issued.Token.OrgID != orgID || issued.Token.Label != "laptop" || issued.Token.Status != "active" {
		t.Fatalf("unexpected issued token metadata: %+v", issued.Token)
	}
	if issued.Token.ExpiresAt == nil {
		t.Fatalf("issued token expires_at is nil")
	}
	parsedExpires, err := time.Parse(time.RFC3339Nano, *issued.Token.ExpiresAt)
	if err != nil {
		t.Fatalf("parse issued token expires_at %q: %v", *issued.Token.ExpiresAt, err)
	}
	if !parsedExpires.Equal(future) {
		t.Fatalf("expires_at = %v, want %v", parsedExpires, future)
	}
	if strings.Count(issueRec.Body.String(), issued.Plain) != 1 {
		t.Fatalf("issued plaintext token should appear exactly once")
	}

	humanMeRec := env.do(http.MethodGet, "/v1/me", authHeaders(issued.Plain), nil)
	if humanMeRec.Code != http.StatusOK {
		t.Fatalf("human token /v1/me status = %d; body=%s", humanMeRec.Code, humanMeRec.Body.String())
	}
	humanMe := decodeBody[meResponse](t, humanMeRec)
	if humanMe.Principal.ID != human.ID || humanMe.Principal.Kind != "human" || humanMe.AgentProfile != nil {
		t.Fatalf("unexpected human /v1/me: %+v", humanMe)
	}
	if humanMe.Token.ID != issued.Token.ID {
		t.Fatalf("/v1/me token id = %q, want %q", humanMe.Token.ID, issued.Token.ID)
	}

	agentIssueRec := env.do(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label": "agent-run",
	})
	if agentIssueRec.Code != http.StatusCreated {
		t.Fatalf("issue agent token status = %d; body=%s", agentIssueRec.Code, agentIssueRec.Body.String())
	}
	agentIssued := decodeBody[identity.IssuedToken](t, agentIssueRec)
	if agentIssued.Token.PrincipalID != agent.ID || agentIssued.Token.ExpiresAt != nil {
		t.Fatalf("unexpected agent token metadata: %+v", agentIssued.Token)
	}
	agentMeRec := env.do(http.MethodGet, "/v1/me", authHeaders(agentIssued.Plain), nil)
	if agentMeRec.Code != http.StatusOK {
		t.Fatalf("agent token /v1/me status = %d; body=%s", agentMeRec.Code, agentMeRec.Body.String())
	}
	agentMe := decodeBody[meResponse](t, agentMeRec)
	if agentMe.Principal.ID != agent.ID || agentMe.Principal.Kind != "agent" {
		t.Fatalf("unexpected agent /v1/me principal: %+v", agentMe.Principal)
	}
	if agentMe.AgentProfile == nil || agentMe.AgentProfile.ID != profile.ID || agentMe.AgentProfile.Provider != "Anthropic" {
		t.Fatalf("unexpected agent /v1/me profile: %+v", agentMe.AgentProfile)
	}

	t.Run("expires_at validation", func(t *testing.T) {
		for _, value := range []any{"", "not-a-time", "2026-12-17", "2026-12-17T12:00:00", 12345} {
			rec := env.do(http.MethodPost, "/v1/principals/"+human.ID+"/tokens", authHeaders(ownerToken), map[string]any{
				"label":      "bad-expiry",
				"expires_at": value,
			})
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		}
		rec := env.do(http.MethodPost, "/v1/principals/"+human.ID+"/tokens", authHeaders(ownerToken), map[string]any{
			"label": "",
		})
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("unknown principal", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/principals/prn_00000000000000000000000000000000/tokens",
			authHeaders(ownerToken), map[string]any{"label": "missing"})
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("revoke invalidates token", func(t *testing.T) {
		revokeRec := env.do(http.MethodDelete, "/v1/tokens/"+issued.Token.ID, authHeaders(ownerToken), nil)
		if revokeRec.Code != http.StatusNoContent {
			t.Fatalf("revoke status = %d, want 204; body=%s", revokeRec.Code, revokeRec.Body.String())
		}
		if revokeRec.Body.Len() != 0 {
			t.Fatalf("revoke response body = %q, want empty", revokeRec.Body.String())
		}
		rec := env.do(http.MethodGet, "/v1/me", authHeaders(issued.Plain), nil)
		payload := assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		if payload.Message != "invalid or expired token" {
			t.Fatalf("revoked token message = %q", payload.Message)
		}
		again := env.do(http.MethodDelete, "/v1/tokens/"+issued.Token.ID, authHeaders(ownerToken), nil)
		if again.Code != http.StatusNoContent {
			t.Fatalf("idempotent revoke status = %d, want 204; body=%s", again.Code, again.Body.String())
		}
	})
}

func TestCrossOrgIsolation(t *testing.T) {
	env := newTestEnv(t, nil)
	bootA, _ := env.bootstrap("Org A", "Owner A", "a@example.com")
	bootB, _ := env.bootstrap("Org B", "Owner B", "b@example.com")
	if bootA.Organization.ID == bootB.Organization.ID {
		t.Fatalf("bootstrap orgs share id %q", bootA.Organization.ID)
	}
	tokenA := bootA.Token.Plain
	tokenB := bootB.Token.Plain

	wsA := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(tokenA), []byte(`{"name":"A-WS"}`)))
	wsB := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(tokenB), []byte(`{"name":"B-WS"}`)))
	projectA := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(tokenA), map[string]any{
		"workspace_id": wsA.ID,
		"name":         "A-Project",
	}))
	projectB := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(tokenB), map[string]any{
		"workspace_id": wsB.ID,
		"name":         "B-Project",
	}))

	listBRec := env.do(http.MethodGet, "/v1/projects", authHeaders(tokenB), nil)
	if listBRec.Code != http.StatusOK {
		t.Fatalf("org B list status = %d; body=%s", listBRec.Code, listBRec.Body.String())
	}
	listB := decodeBody[listProjectsResponse](t, listBRec)
	if len(listB.Projects) != 1 || listB.Projects[0].ID != projectB.ID || listB.Projects[0].OrgID != bootB.Organization.ID {
		t.Fatalf("org B projects = %+v, want only %s", listB.Projects, projectB.ID)
	}

	listARec := env.do(http.MethodGet, "/v1/projects", authHeaders(tokenA), nil)
	if listARec.Code != http.StatusOK {
		t.Fatalf("org A list status = %d; body=%s", listARec.Code, listARec.Body.String())
	}
	listA := decodeBody[listProjectsResponse](t, listARec)
	if len(listA.Projects) != 1 || listA.Projects[0].ID != projectA.ID {
		t.Fatalf("org A projects = %+v, want only %s", listA.Projects, projectA.ID)
	}

	t.Run("foreign workspace list rejected", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/projects?workspace_id="+wsA.ID, authHeaders(tokenB), nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("create project in foreign workspace rejected", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/projects", authHeaders(tokenB), map[string]any{
			"workspace_id": wsA.ID,
			"name":         "Hijack",
		})
		assertError(t, rec, http.StatusNotFound, "not_found", "")
		listARec := env.do(http.MethodGet, "/v1/projects", authHeaders(tokenA), nil)
		listA := decodeBody[listProjectsResponse](t, listARec)
		if len(listA.Projects) != 1 || listA.Projects[0].ID != projectA.ID {
			t.Fatalf("org A projects changed after foreign create attempt: %+v", listA.Projects)
		}
	})

	t.Run("foreign principal token issue rejected", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/principals/"+bootA.Owner.ID+"/tokens", authHeaders(tokenB), map[string]any{
			"label": "cross-org",
		})
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})

	t.Run("foreign token revoke rejected and token stays active", func(t *testing.T) {
		rec := env.do(http.MethodDelete, "/v1/tokens/"+bootA.Token.Token.ID, authHeaders(tokenB), nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
		meRec := env.do(http.MethodGet, "/v1/me", authHeaders(tokenA), nil)
		if meRec.Code != http.StatusOK {
			t.Fatalf("org A token stopped working after foreign revoke attempt: %d %s", meRec.Code, meRec.Body.String())
		}
	})

	t.Run("org id cannot be supplied by client", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/workspaces", authHeaders(tokenB), map[string]any{
			"name":   "Injected",
			"org_id": bootA.Organization.ID,
		})
		payload := assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		if !strings.Contains(payload.Message, "unknown field") {
			t.Fatalf("message = %q, want unknown field error", payload.Message)
		}
	})
}

func TestRequestValidationAndMethodHandling(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme", "Ada", "ada@example.com")
	token := boot.Token.Plain

	cases := []struct {
		name   string
		method string
		target string
		body   []byte
	}{
		{"malformed json", http.MethodPost, "/v1/workspaces", []byte(`{"name":`)},
		{"empty body", http.MethodPost, "/v1/workspaces", nil},
		{"whitespace body", http.MethodPost, "/v1/workspaces", []byte("   \n\t ")},
		{"trailing object", http.MethodPost, "/v1/workspaces", []byte(`{"name":"a"}{"name":"b"}`)},
		{"trailing garbage", http.MethodPost, "/v1/workspaces", []byte(`{"name":"a"} trailing`)},
		{"unknown field", http.MethodPost, "/v1/workspaces", []byte(`{"name":"a","bogus":true}`)},
		{"wrong type", http.MethodPost, "/v1/workspaces", []byte(`{"name":123}`)},
		{"array body", http.MethodPost, "/v1/workspaces", []byte(`[]`)},
		{"oversized body", http.MethodPost, "/v1/workspaces", []byte(`{"name":"` + strings.Repeat("a", 1<<20) + `"}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string]string{
				"Authorization": "Bearer " + token,
				"X-Request-ID":  "req-validation-1",
			}
			rec := env.do(tc.method, tc.target, headers, tc.body)
			payload := assertError(t, rec, http.StatusBadRequest, "invalid_argument", "req-validation-1")
			if payload.Retryable {
				t.Fatalf("retryable = true, want false")
			}
		})
	}

	t.Run("oversized message actionable", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/workspaces", authHeaders(token),
			[]byte(`{"name":"`+strings.Repeat("a", 1<<20)+`"}`))
		payload := assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		if !strings.Contains(payload.Message, "1048576") {
			t.Fatalf("message = %q, want size limit detail", payload.Message)
		}
	})

	t.Run("principal validation", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/principals", authHeaders(token), map[string]any{
			"kind":         "robot",
			"display_name": "R2",
		})
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/principals", authHeaders(token), map[string]any{
			"kind":             "human",
			"display_name":     "Ada",
			"agent_parameters": map[string]any{"provider": "x", "model": "y"},
		})
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/principals", authHeaders(token), map[string]any{
			"kind":         "agent",
			"display_name": "No Params",
		})
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/principals", authHeaders(token), map[string]any{
			"kind":             "agent",
			"display_name":     "Bad Params",
			"agent_parameters": map[string]any{"model": "missing-provider"},
		})
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/principals", authHeaders(token), []byte(`{
			"kind":"agent",
			"display_name":"Unknown Field",
			"agent_parameters":{"provider":"p","model":"m","unknown":1}
		}`))
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("bootstrap body validation", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/bootstrap", authHeaders(env.bootstrapToken), []byte(`{"organization_name":"","owner_display_name":"","owner_email":""}`))
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/bootstrap", authHeaders(env.bootstrapToken), []byte(`{"organization_name":"A","owner_display_name":"B","owner_email":"e","extra":1}`))
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")

		rec = env.do(http.MethodPost, "/v1/bootstrap", authHeaders(env.bootstrapToken), []byte(`{not-json`))
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("method not allowed is JSON envelope with Allow", func(t *testing.T) {
		rec := env.do(http.MethodPatch, "/v1/me", map[string]string{
			"Authorization": "Bearer " + token,
			"X-Request-ID":  "req-method-1",
		}, nil)
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "req-method-1")
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}

		rec = env.do(http.MethodPatch, "/v1/bootstrap", map[string]string{"X-Request-ID": "req-method-2"}, []byte(`{}`))
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "req-method-2")
		if allow := rec.Header().Get("Allow"); allow != "POST" {
			t.Fatalf("Allow = %q, want POST", allow)
		}

		rec = env.do(http.MethodPatch, "/v1/workspaces", authHeaders(token), nil)
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "")
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD, POST" {
			t.Fatalf("Allow = %q, want GET, HEAD, POST", allow)
		}

		rec = env.do(http.MethodDelete, "/v1/principals/prn_x/tokens", authHeaders(token), nil)
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "")
		if allow := rec.Header().Get("Allow"); allow != "POST" {
			t.Fatalf("Allow = %q, want POST", allow)
		}
	})

	t.Run("unknown route and request id propagation", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/does-not-exist", map[string]string{"X-Request-ID": "req-unknown-1"}, nil)
		payload := assertError(t, rec, http.StatusNotFound, "not_found", "req-unknown-1")
		if payload.Retryable {
			t.Fatalf("not_found retryable = true")
		}
	})

	t.Run("generated request id appears in error envelope", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/me", nil, nil)
		payload := assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		if !id.Valid(id.PrefixRequest, payload.RequestID) {
			t.Fatalf("generated request id %q is invalid", payload.RequestID)
		}
	})
}

func TestLogsDoNotLeakTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme", "Ada", "ada@example.com")
	ownerToken := boot.Token.Plain

	wsRec := env.do(http.MethodPost, "/v1/workspaces", authHeaders(ownerToken), []byte(`{"name":"Core"}`))
	if wsRec.Code != http.StatusCreated {
		t.Fatalf("create workspace status = %d; body=%s", wsRec.Code, wsRec.Body.String())
	}

	humanRec := env.do(http.MethodPost, "/v1/principals", authHeaders(ownerToken), map[string]any{
		"kind":         "human",
		"display_name": "Grace",
		"email":        "grace@example.com",
	})
	if humanRec.Code != http.StatusCreated {
		t.Fatalf("create human status = %d; body=%s", humanRec.Code, humanRec.Body.String())
	}
	human := decodeBody[createPrincipalResponse](t, humanRec).Principal

	issuedRec := env.do(http.MethodPost, "/v1/principals/"+human.ID+"/tokens", authHeaders(ownerToken), map[string]any{"label": "secret"})
	if issuedRec.Code != http.StatusCreated {
		t.Fatalf("issue token status = %d; body=%s", issuedRec.Code, issuedRec.Body.String())
	}
	issued := decodeBody[identity.IssuedToken](t, issuedRec)

	if rec := env.do(http.MethodGet, "/v1/me", authHeaders(issued.Plain), nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/me status = %d", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/v1/tokens/"+issued.Token.ID, authHeaders(ownerToken), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/v1/me", authHeaders(issued.Plain), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked GET /v1/me status = %d", rec.Code)
	}
	// Wrong bootstrap token too, to exercise auth failures in logs.
	if rec := env.do(http.MethodPost, "/v1/bootstrap", authHeaders("wrong-bootstrap-secret"), []byte(`{}`)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bootstrap status = %d", rec.Code)
	}

	logs := env.logBuf.String()
	if !strings.Contains(logs, `"http request"`) {
		t.Fatalf("expected request logs, got: %s", logs)
	}
	for _, secret := range []string{env.bootstrapToken, ownerToken, issued.Plain, "wrong-bootstrap-secret"} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("logs leaked secret %q: %s", secret, logs)
		}
	}
	if strings.Contains(strings.ToLower(logs), "authorization") || strings.Contains(logs, "Bearer") {
		t.Fatalf("logs leaked Authorization header: %s", logs)
	}
}
