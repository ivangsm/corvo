package api_test

import (
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
)

func TestBootstrapSingleUseHTTP(t *testing.T) {
	env := newTestEnv(t, nil)
	first := env.provisionOrg("Single Use Org")
	if first.Organization.ID == "" || first.Token.Plain == "" {
		t.Fatalf("first bootstrap incomplete: %+v", first)
	}
	second := env.doWithToken(http.MethodPost, "/v1/bootstrap", env.bootstrapToken, map[string]any{
		"organization_name":  "Second Org",
		"owner_display_name": "Second Owner",
		"owner_email":        "second@example.com",
	})
	assertError(t, second, http.StatusConflict, "conflict", "")
	rows := env.queryRows(`SELECT record::id(id) AS id FROM organization;`, nil)
	if len(rows) != 1 {
		t.Fatalf("organization rows after single-use bootstrap = %d, want 1", len(rows))
	}
	principalRows := env.queryRows(`SELECT record::id(id) AS id FROM principal;`, nil)
	if len(principalRows) != 1 {
		t.Fatalf("principal rows after single-use bootstrap = %d, want 1", len(principalRows))
	}
	tokenRows := env.queryRows(`SELECT record::id(id) AS id FROM api_token;`, nil)
	if len(tokenRows) != 1 {
		t.Fatalf("api_token rows after single-use bootstrap = %d, want 1", len(tokenRows))
	}
	meRec := env.doWithToken(http.MethodGet, "/v1/me", first.Token.Plain, nil)
	assertStatus(t, meRec, http.StatusOK)
}

func TestAdministrativeRBACOverHTTP(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("RBAC API")
	member, memberToken := env.createHumanTokenWithRole(fx.Token, "API Member", "member")

	agentRec := env.doWithToken(http.MethodPost, "/v1/principals", fx.Token, map[string]any{
		"kind": "agent", "display_name": "API Agent",
		"agent_parameters": map[string]any{"provider": "test", "model": "test-model"},
	})
	agent := decodeBodyAt[createPrincipalResponse](t, agentRec, http.StatusCreated).Principal
	agentToken := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", fx.Token, map[string]any{
		"label": "agent",
	}), http.StatusCreated).Plain

	for _, tc := range []struct {
		name    string
		method  string
		target  string
		token   string
		body    any
		status  int
		errCode string
	}{
		{"member create workspace", http.MethodPost, "/v1/workspaces", memberToken, map[string]any{"name": "Nope"}, http.StatusForbidden, "forbidden"},
		{"agent create workspace", http.MethodPost, "/v1/workspaces", agentToken, map[string]any{"name": "Nope"}, http.StatusForbidden, "forbidden"},
		{"member create project", http.MethodPost, "/v1/projects", memberToken, map[string]any{"workspace_id": fx.Workspace.ID, "name": "Nope"}, http.StatusForbidden, "forbidden"},
		{"agent create project", http.MethodPost, "/v1/projects", agentToken, map[string]any{"workspace_id": fx.Workspace.ID, "name": "Nope"}, http.StatusForbidden, "forbidden"},
		{"member create principal", http.MethodPost, "/v1/principals", memberToken, map[string]any{"kind": "human", "display_name": "Nope"}, http.StatusForbidden, "forbidden"},
		{"member issue token", http.MethodPost, "/v1/principals/" + fx.Owner.ID + "/tokens", memberToken, map[string]any{"label": "nope"}, http.StatusForbidden, "forbidden"},
		{"agent issue token", http.MethodPost, "/v1/principals/" + fx.Owner.ID + "/tokens", agentToken, map[string]any{"label": "nope"}, http.StatusForbidden, "forbidden"},
		{"member revoke token", http.MethodDelete, "/v1/tokens/tok_00000000000000000000000000000000", memberToken, nil, http.StatusForbidden, "forbidden"},
		{"member create instruction", http.MethodPost, "/v1/instructions", memberToken, map[string]any{"scope": "org", "title": "t", "body": "b"}, http.StatusForbidden, "forbidden"},
		{"agent create instruction", http.MethodPost, "/v1/instructions", agentToken, map[string]any{"scope": "org", "title": "t", "body": "b"}, http.StatusForbidden, "forbidden"},
		{"member update workflow", http.MethodPut, "/v1/projects/" + fx.Project.ID + "/workflow", memberToken, map[string]any{
			"name": "flow",
			"definition": map[string]any{
				"initial_state": "todo",
				"states":        []map[string]any{{"name": "todo"}, {"name": "done"}},
				"transitions":   []map[string]any{{"from": "todo", "to": "done"}},
			},
		}, http.StatusForbidden, "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.doWithToken(tc.method, tc.target, tc.token, tc.body)
			assertError(t, rec, tc.status, tc.errCode, "")
		})
	}

	// Owner (role owner) remains administrative and succeeds.
	wsRec := env.doWithToken(http.MethodPost, "/v1/workspaces", fx.Token, map[string]any{"name": "Owner WS"})
	assertStatus(t, wsRec, http.StatusCreated)

	// Lesson review: proposer self, member and agent cannot review; admin can.
	lessonRec := env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/lessons", fx.Token, map[string]any{
		"title": "API lesson", "rule": "rule", "condition": "condition", "evidence": []string{"cap_1"},
	})
	lesson := decodeBodyAt[learning.Lesson](t, lessonRec, http.StatusCreated)
	for _, tok := range []string{fx.Token, memberToken, agentToken} {
		rec := env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", tok, map[string]any{"decision": "approve", "note": "nope"})
		assertError(t, rec, http.StatusForbidden, "forbidden", "")
	}
	admin, adminToken := env.createHumanTokenWithRole(fx.Token, "API Admin", "admin")
	reviewed := decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", adminToken, map[string]any{
		"decision": "approve", "note": "ok",
	}), http.StatusOK)
	if reviewed.Status != "active" || reviewed.ReviewedBy == nil || *reviewed.ReviewedBy != admin.ID {
		t.Fatalf("reviewed lesson = %+v", reviewed)
	}
	_ = member
}

func TestListBoundaryAndReferentialHTTP(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Boundary Alpha")
	fxB := env.newProjectFixture("Boundary Beta")

	lessonRec := env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/lessons", fx.Token, map[string]any{
		"title": "Boundary lesson", "rule": "rule", "condition": "condition", "evidence": []string{"cap_1"},
	})
	lesson := decodeBodyAt[learning.Lesson](t, lessonRec, http.StatusCreated)

	// Proposed lessons resolve project ownership like other endpoints.
	foreign := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fxB.Project.ID, fx.Token, nil)
	assertError(t, foreign, http.StatusNotFound, "not_found", "")
	unknown := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fx.Project.ID+"&bogus=1", fx.Token, nil)
	assertError(t, unknown, http.StatusBadRequest, "invalid_argument", "")
	duplicate := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fx.Project.ID+"&project_id="+fx.Project.ID, fx.Token, nil)
	assertError(t, duplicate, http.StatusBadRequest, "invalid_argument", "")
	ok := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fx.Project.ID, fx.Token, nil)
	listed := decodeBodyAt[struct {
		Lessons []learning.Lesson `json:"lessons"`
	}](t, ok, http.StatusOK)
	if len(listed.Lessons) != 1 || listed.Lessons[0].ID != lesson.ID {
		t.Fatalf("proposed lessons = %+v", listed.Lessons)
	}

	// Strict list query validation on other endpoints.
	for _, path := range []string{
		"/v1/projects?bogus=1",
		"/v1/projects/" + fx.Project.ID + "/tasks?bogus=1",
		"/v1/instructions/effective?bogus=1",
		"/v1/lessons/active?bogus=1",
		"/v1/conflicts?bogus=1",
		"/v1/confirmations/review-queue?bogus=1",
	} {
		rec := env.doWithToken(http.MethodGet, path, fx.Token, nil)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	}

	// Feedback targets must exist in tenant/project scope.
	missingFeedback := env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/feedback", fx.Token, map[string]any{
		"target_type": "task", "target_id": "tsk_missing_target", "outcome": "accepted", "note": "x",
	})
	assertError(t, missingFeedback, http.StatusNotFound, "not_found", "")
}
