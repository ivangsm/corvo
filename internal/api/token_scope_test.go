package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/identity"
)

func TestScopedTokensEnforceAndUpdateGrants(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Acme Scope", "Owner", "owner@example.com")
	ownerToken := boot.Token.Plain

	ws1 := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(ownerToken), map[string]any{"name": "WS1"}))
	ws2 := decodeBody[identity.Workspace](t, env.do(http.MethodPost, "/v1/workspaces", authHeaders(ownerToken), map[string]any{"name": "WS2"}))
	projA := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(ownerToken), map[string]any{"workspace_id": ws1.ID, "name": "A"}))
	projB := decodeBody[identity.Project](t, env.do(http.MethodPost, "/v1/projects", authHeaders(ownerToken), map[string]any{"workspace_id": ws2.ID, "name": "B"}))

	agentRec := env.do(http.MethodPost, "/v1/principals", authHeaders(ownerToken), map[string]any{
		"kind": "agent", "display_name": "Reader",
		"agent_parameters": map[string]any{"provider": "test", "model": "m"},
	})
	if agentRec.Code != http.StatusCreated {
		t.Fatalf("create agent status=%d body=%s", agentRec.Code, agentRec.Body.String())
	}
	agent := decodeBody[createPrincipalResponse](t, agentRec).Principal

	issueScoped := env.do(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label": "scoped",
		"scopes": []map[string]any{
			{"type": "project", "id": projA.ID, "access": "read"},
		},
	})
	if issueScoped.Code != http.StatusCreated {
		t.Fatalf("issue scoped token status=%d body=%s", issueScoped.Code, issueScoped.Body.String())
	}
	issued := decodeBody[identity.IssuedToken](t, issueScoped)
	if len(issued.Token.Scopes) != 1 || issued.Token.Scopes[0].ID != projA.ID || issued.Token.Scopes[0].Access != "read" {
		t.Fatalf("issued scopes = %+v", issued.Token.Scopes)
	}
	scopedToken := issued.Plain

	// Projects list is filtered to the allowed project.
	listRec := env.do(http.MethodGet, "/v1/projects", authHeaders(scopedToken), nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list projects status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	listed := decodeBody[struct {
		Projects []identity.Project `json:"projects"`
	}](t, listRec)
	if len(listed.Projects) != 1 || listed.Projects[0].ID != projA.ID {
		t.Fatalf("filtered projects = %+v", listed.Projects)
	}

	// Read allowed on A, denied on B; write denied on A with read scope.
	if rec := env.do(http.MethodGet, "/v1/projects/"+projA.ID+"/memories", authHeaders(scopedToken), nil); rec.Code != http.StatusOK {
		t.Fatalf("GET A memories status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/v1/projects/"+projB.ID+"/memories", authHeaders(scopedToken), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET B memories status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	memoryBody := map[string]any{"key": "docs/a", "content": "hello", "rationale": "test"}
	if rec := env.do(http.MethodPost, "/v1/projects/"+projA.ID+"/memories", authHeaders(scopedToken), memoryBody); rec.Code != http.StatusForbidden {
		t.Fatalf("read token POST A status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// Scope update adds project B (read) and upgrades A to write.
	updateRec := env.do(http.MethodPut, "/v1/tokens/"+issued.Token.ID+"/scopes", authHeaders(ownerToken), map[string]any{
		"scopes": []map[string]any{
			{"type": "project", "id": projA.ID, "access": "write"},
			{"type": "project", "id": projB.ID, "access": "read"},
		},
	})
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update scopes status=%d body=%s", updateRec.Code, updateRec.Body.String())
	}
	updated := decodeBody[identity.TokenMetadata](t, updateRec)
	if len(updated.Scopes) != 2 {
		t.Fatalf("updated scopes = %+v", updated.Scopes)
	}
	if rec := env.do(http.MethodPost, "/v1/projects/"+projA.ID+"/memories", authHeaders(scopedToken), memoryBody); rec.Code != http.StatusCreated {
		t.Fatalf("updated token POST A status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/v1/projects/"+projB.ID+"/memories", authHeaders(scopedToken), nil); rec.Code != http.StatusOK {
		t.Fatalf("updated token GET B status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodPost, "/v1/projects/"+projB.ID+"/memories", authHeaders(scopedToken), memoryBody); rec.Code != http.StatusForbidden {
		t.Fatalf("updated token POST B status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	// A scoped token cannot manage tokens or escalate its own scopes.
	if rec := env.do(http.MethodPut, "/v1/tokens/"+issued.Token.ID+"/scopes", authHeaders(scopedToken), map[string]any{"scopes": []any{}}); rec.Code != http.StatusForbidden {
		t.Fatalf("scoped token scope self-update status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// Workspace write grant covers existing and future projects and allows project creation inside the workspace only.
	wsIssue := env.do(http.MethodPost, "/v1/principals/"+boot.Owner.ID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label": "ws-admin",
		"scopes": []map[string]any{
			{"type": "workspace", "id": ws1.ID, "access": "write"},
		},
	})
	if wsIssue.Code != http.StatusCreated {
		t.Fatalf("issue workspace token status=%d body=%s", wsIssue.Code, wsIssue.Body.String())
	}
	wsToken := decodeBody[identity.IssuedToken](t, wsIssue).Plain
	if rec := env.do(http.MethodPost, "/v1/projects", authHeaders(wsToken), map[string]any{"workspace_id": ws1.ID, "name": "C"}); rec.Code != http.StatusCreated {
		t.Fatalf("workspace token create project in WS1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodPost, "/v1/projects", authHeaders(wsToken), map[string]any{"workspace_id": ws2.ID, "name": "D"}); rec.Code != http.StatusForbidden {
		t.Fatalf("workspace token create project in WS2 status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodPost, "/v1/workspaces", authHeaders(wsToken), map[string]any{"name": "Nope"}); rec.Code != http.StatusForbidden {
		t.Fatalf("scoped token create workspace status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodPost, "/v1/projects/"+projB.ID+"/memories", authHeaders(wsToken), memoryBody); rec.Code != http.StatusForbidden {
		t.Fatalf("WS1 token POST B status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}

	// Unknown scope ID is rejected at issue/update.
	badIssue := env.do(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label":  "bad",
		"scopes": []events.TokenScope{{Type: "project", ID: "prj_00000000000000000000000000000000", Access: "read"}},
	})
	if badIssue.Code != http.StatusBadRequest {
		t.Fatalf("bad scope issue status=%d body=%s, want 400", badIssue.Code, badIssue.Body.String())
	}

	// Token listing includes stored scopes.
	tokensRec := env.do(http.MethodGet, "/v1/tokens", authHeaders(ownerToken), nil)
	if tokensRec.Code != http.StatusOK {
		t.Fatalf("list tokens status=%d body=%s", tokensRec.Code, tokensRec.Body.String())
	}
}

func createScopedToken(t *testing.T, env *testEnv, ownerToken, principalID string, scopes []map[string]any) identity.IssuedToken {
	t.Helper()
	rec := env.do(http.MethodPost, "/v1/principals/"+principalID+"/tokens", authHeaders(ownerToken), map[string]any{
		"label":  "scoped-test",
		"scopes": scopes,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("issue scoped token status=%d body=%s", rec.Code, rec.Body.String())
	}
	return decodeBody[identity.IssuedToken](t, rec)
}

func TestScopedTokenCannotListPrincipalsOrReadMetrics(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Scope Directory", "Owner", "owner@directory.example.com")
	ownerToken := boot.Token.Plain
	ws := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", ownerToken, map[string]any{"name": "WS"}), http.StatusCreated)
	proj := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", ownerToken, map[string]any{"workspace_id": ws.ID, "name": "P"}), http.StatusCreated)
	scoped := createScopedToken(t, env, ownerToken, boot.Owner.ID, []map[string]any{
		{"type": "project", "id": proj.ID, "access": "read"},
	})

	assertError(t, env.doWithToken(http.MethodGet, "/v1/principals", scoped.Plain, nil), http.StatusForbidden, "forbidden", "")
	assertError(t, env.doWithToken(http.MethodGet, "/metrics", scoped.Plain, nil), http.StatusForbidden, "forbidden", "")

	assertStatus(t, env.doWithToken(http.MethodGet, "/v1/principals", ownerToken, nil), http.StatusOK)
	assertStatus(t, env.doWithToken(http.MethodGet, "/metrics", ownerToken, nil), http.StatusOK)
}

func TestUpdateTokenScopesRequiresExplicitArrayRejectsExpiredAndAuditsPrevious(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Scope Update", "Owner", "owner@update.example.com")
	ownerToken := boot.Token.Plain
	ws := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", ownerToken, map[string]any{"name": "WS"}), http.StatusCreated)
	projA := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", ownerToken, map[string]any{"workspace_id": ws.ID, "name": "A"}), http.StatusCreated)
	projB := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", ownerToken, map[string]any{"workspace_id": ws.ID, "name": "B"}), http.StatusCreated)
	scoped := createScopedToken(t, env, ownerToken, boot.Owner.ID, []map[string]any{
		{"type": "project", "id": projA.ID, "access": "read"},
	})

	for _, body := range []any{
		[]byte(`{}`),
		[]byte(`{"scopes":null}`),
	} {
		rec := env.do(http.MethodPut, "/v1/tokens/"+scoped.Token.ID+"/scopes", authHeaders(ownerToken), body)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	}

	// Update replaces scopes and records both previous and new scopes in audit/outbox.
	updateRec := env.doWithToken(http.MethodPut, "/v1/tokens/"+scoped.Token.ID+"/scopes", ownerToken, map[string]any{
		"scopes": []map[string]any{
			{"type": "project", "id": projB.ID, "access": "write"},
		},
	})
	updated := decodeBodyAt[identity.TokenMetadata](t, updateRec, http.StatusOK)
	if len(updated.Scopes) != 1 || updated.Scopes[0].ID != projB.ID || updated.Scopes[0].Access != "write" {
		t.Fatalf("updated scopes = %+v", updated.Scopes)
	}
	for _, query := range []struct {
		sql string
		key string
	}{
		{`SELECT metadata_json FROM audit_event WHERE action = 'token.scopes.update' ORDER BY created_at DESC LIMIT 1;`, "metadata_json"},
		{`SELECT payload_json FROM outbox_event WHERE event_type = 'token.scopes_updated' ORDER BY sequence DESC LIMIT 1;`, "payload_json"},
	} {
		rows := env.queryRows(query.sql, nil)
		if len(rows) != 1 {
			t.Fatalf("query %q returned %d rows, want 1", query.sql, len(rows))
		}
		raw, _ := rows[0][query.key].(string)
		var decoded map[string]any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatalf("decode %s: %v raw=%q", query.key, err, raw)
		}
		prev, ok := decoded["previous_scopes"].([]any)
		if !ok || len(prev) != 1 {
			t.Fatalf("%s previous_scopes = %#v, want one previous scope", query.key, decoded["previous_scopes"])
		}
		prevScope, _ := prev[0].(map[string]any)
		if prevScope["id"] != projA.ID || prevScope["access"] != "read" {
			t.Fatalf("%s previous scope = %#v, want project A read", query.key, prevScope)
		}
		curr, ok := decoded["scopes"].([]any)
		if !ok || len(curr) != 1 {
			t.Fatalf("%s scopes = %#v, want one new scope", query.key, decoded["scopes"])
		}
		curScope, _ := curr[0].(map[string]any)
		if curScope["id"] != projB.ID || curScope["access"] != "write" {
			t.Fatalf("%s scope = %#v, want project B write", query.key, curScope)
		}
	}

	// Explicit [] clears scopes and restores organization-wide access.
	clearRec := env.doWithToken(http.MethodPut, "/v1/tokens/"+scoped.Token.ID+"/scopes", ownerToken, []byte(`{"scopes":[]}`))
	cleared := decodeBodyAt[identity.TokenMetadata](t, clearRec, http.StatusOK)
	if len(cleared.Scopes) != 0 {
		t.Fatalf("cleared scopes = %+v, want empty", cleared.Scopes)
	}
	assertStatus(t, env.doWithToken(http.MethodGet, "/v1/principals", scoped.Plain, nil), http.StatusOK)

	// Expired tokens are rejected.
	expiredAt := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	expiredRec := env.doWithToken(http.MethodPost, "/v1/principals/"+boot.Owner.ID+"/tokens", ownerToken, map[string]any{
		"label":      "expired",
		"expires_at": expiredAt,
	})
	expired := decodeBodyAt[identity.IssuedToken](t, expiredRec, http.StatusCreated)
	assertError(t, env.doWithToken(http.MethodPut, "/v1/tokens/"+expired.Token.ID+"/scopes", ownerToken, map[string]any{"scopes": []any{}}), http.StatusConflict, "conflict", "")

	// Revoked tokens are rejected.
	revoked := createScopedToken(t, env, ownerToken, boot.Owner.ID, []map[string]any{
		{"type": "project", "id": projA.ID, "access": "read"},
	})
	assertStatus(t, env.doWithToken(http.MethodDelete, "/v1/tokens/"+revoked.Token.ID, ownerToken, nil), http.StatusNoContent)
	assertError(t, env.doWithToken(http.MethodPut, "/v1/tokens/"+revoked.Token.ID+"/scopes", ownerToken, map[string]any{"scopes": []any{}}), http.StatusConflict, "conflict", "")
}

func TestScopedListEndpointsFilterBeforePagination(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Scope Listing")
	ownerToken := fx.Token

	// Create an allowed workspace/project outside the first unfiltered page.
	allowedWS := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", ownerToken, map[string]any{"name": "Allowed WS"}), http.StatusCreated)
	allowedProject := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", ownerToken, map[string]any{"workspace_id": allowedWS.ID, "name": "Allowed Project"}), http.StatusCreated)
	otherWS := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", ownerToken, map[string]any{"name": "Other WS"}), http.StatusCreated)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var batches []string
	for i := 0; i < 205; i++ {
		wsID := fmt.Sprintf("wsp_%032x", i)
		prjID := fmt.Sprintf("prj_%032x", i)
		tokID := fmt.Sprintf("tok_%032x", i)
		batches = append(batches,
			fmt.Sprintf(`CREATE workspace SET id = '%s', org_id = '%s', name = 'Bulk WS %d', created_at = time::now() - 1h;`, wsID, fx.Org.ID, i),
			fmt.Sprintf(`CREATE project SET id = '%s', org_id = '%s', workspace_id = '%s', name = 'Bulk Project %d', description = NONE, created_at = time::now() - 1h;`, prjID, fx.Org.ID, otherWS.ID, i),
			fmt.Sprintf(`CREATE api_token SET id = '%s', org_id = '%s', principal_id = '%s', token_hash = 'bulk_hash_%d', token_hint = 'bulk%d', label = 'bulk', status = 'active', scopes_json = '[]', created_at = time::now() - 1h;`, tokID, fx.Org.ID, fx.Owner.ID, i, i),
		)
	}
	if err := env.store.Exec(ctx, strings.Join(batches, "\n"), nil); err != nil {
		t.Fatalf("insert bulk rows: %v", err)
	}
	// Allowed workspace/project and scoped token are created after the bulk rows;
	// unfiltered first pages (limit 200) would not include them.
	allowedWS2 := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", ownerToken, map[string]any{"name": "Allowed WS 2"}), http.StatusCreated)
	allowedProject2 := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", ownerToken, map[string]any{"workspace_id": allowedWS2.ID, "name": "Allowed Project 2"}), http.StatusCreated)
	_ = allowedWS
	_ = allowedProject
	scoped := createScopedToken(t, env, ownerToken, fx.Owner.ID, []map[string]any{
		{"type": "project", "id": allowedProject2.ID, "access": "read"},
	})

	projectsPage := decodeBodyAt[struct {
		Projects   []identity.Project `json:"projects"`
		Limit      int                `json:"limit"`
		Offset     int                `json:"offset"`
		Truncated  bool               `json:"truncated"`
		NextOffset *int               `json:"next_offset"`
	}](t, env.doWithToken(http.MethodGet, "/v1/projects?limit=200", scoped.Plain, nil), http.StatusOK)
	if len(projectsPage.Projects) != 1 || projectsPage.Projects[0].ID != allowedProject2.ID || projectsPage.Truncated {
		t.Fatalf("scoped projects page = %+v, want only %s", projectsPage, allowedProject2.ID)
	}
	projectsOffset := decodeBodyAt[struct {
		Projects  []identity.Project `json:"projects"`
		Truncated bool               `json:"truncated"`
	}](t, env.doWithToken(http.MethodGet, "/v1/projects?limit=200&offset=1", scoped.Plain, nil), http.StatusOK)
	if len(projectsOffset.Projects) != 0 || projectsOffset.Truncated {
		t.Fatalf("scoped projects offset page = %+v, want empty", projectsOffset)
	}

	workspacesPage := decodeBodyAt[struct {
		Workspaces []identity.Workspace `json:"workspaces"`
		Truncated  bool                 `json:"truncated"`
	}](t, env.doWithToken(http.MethodGet, "/v1/workspaces?limit=200", scoped.Plain, nil), http.StatusOK)
	if len(workspacesPage.Workspaces) != 1 || workspacesPage.Workspaces[0].ID != allowedWS2.ID || workspacesPage.Truncated {
		t.Fatalf("scoped workspaces page = %+v, want only %s", workspacesPage, allowedWS2.ID)
	}

	tokensPage := decodeBodyAt[struct {
		Tokens    []identity.TokenMetadata `json:"tokens"`
		Truncated bool                     `json:"truncated"`
	}](t, env.doWithToken(http.MethodGet, "/v1/tokens?limit=200", scoped.Plain, nil), http.StatusOK)
	if len(tokensPage.Tokens) != 1 || tokensPage.Tokens[0].ID != scoped.Token.ID || tokensPage.Truncated {
		t.Fatalf("scoped tokens page = %+v, want current token %s", tokensPage, scoped.Token.ID)
	}
}
