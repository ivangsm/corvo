package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
)

func TestPanelListEndpoints(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Panel Alpha")
	fxB := env.newProjectFixture("Panel Beta")

	extraWS := decodeBodyAt[identity.Workspace](t, env.doWithToken(http.MethodPost, "/v1/workspaces", fx.Token, map[string]any{
		"name": "Panel Alpha Second WS",
	}), http.StatusCreated)
	extraProject := decodeBodyAt[identity.Project](t, env.doWithToken(http.MethodPost, "/v1/projects", fx.Token, map[string]any{
		"workspace_id": extraWS.ID,
		"name":         "Panel Alpha Second Project",
	}), http.StatusCreated)

	agentPrincipal := decodeBodyAt[createPrincipalResponse](t, env.doWithToken(http.MethodPost, "/v1/principals", fx.Token, map[string]any{
		"kind":         "agent",
		"display_name": "Panel Agent",
		"agent_parameters": map[string]any{
			"provider":       "test",
			"model":          "test-model",
			"execution_mode": "turbo",
		},
	}), http.StatusCreated).Principal
	agentIssued := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(http.MethodPost, "/v1/principals/"+agentPrincipal.ID+"/tokens", fx.Token, map[string]any{
		"label": "panel-agent-token",
	}), http.StatusCreated)
	humanPrincipal := decodeBodyAt[createPrincipalResponse](t, env.doWithToken(http.MethodPost, "/v1/principals", fx.Token, map[string]any{
		"kind":         "human",
		"display_name": "Panel Human",
	}), http.StatusCreated).Principal
	humanIssued := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(http.MethodPost, "/v1/principals/"+humanPrincipal.ID+"/tokens", fx.Token, map[string]any{
		"label": "panel-human-token",
	}), http.StatusCreated)

	t.Run("unauthenticated requests are 401", func(t *testing.T) {
		for _, target := range []string{
			"/v1/workspaces",
			"/v1/principals",
			"/v1/tokens",
			"/v1/confirmations/pending",
			"/v1/lessons/proposed",
		} {
			rec := env.do(http.MethodGet, target, map[string]string{"X-Request-ID": "req-panel-unauth"}, nil)
			assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "req-panel-unauth")
		}
	})

	t.Run("workspaces list scoped and deterministic", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/workspaces", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-workspaces",
		}, nil)
		if rec.Header().Get("X-Request-ID") != "req-panel-workspaces" {
			t.Fatalf("X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		list := decodeBodyAt[struct {
			Workspaces []identity.Workspace `json:"workspaces"`
		}](t, rec, http.StatusOK)
		if list.Workspaces == nil || len(list.Workspaces) != 2 {
			t.Fatalf("workspaces = %#v", list.Workspaces)
		}
		seen := map[string]bool{}
		for _, ws := range list.Workspaces {
			if ws.OrgID != fx.Org.ID {
				t.Fatalf("foreign workspace leaked: %+v", ws)
			}
			seen[ws.ID] = true
		}
		if !seen[fx.Workspace.ID] || !seen[extraWS.ID] {
			t.Fatalf("workspaces missing expected ids: %+v", list.Workspaces)
		}

		again := decodeBodyAt[struct {
			Workspaces []identity.Workspace `json:"workspaces"`
		}](t, env.doWithToken(http.MethodGet, "/v1/workspaces", fx.Token, nil), http.StatusOK)
		if len(again.Workspaces) != len(list.Workspaces) {
			t.Fatalf("workspaces changed between calls")
		}
		for i := range list.Workspaces {
			if again.Workspaces[i].ID != list.Workspaces[i].ID {
				t.Fatalf("workspaces order not deterministic: %v vs %v", list.Workspaces, again.Workspaces)
			}
		}

		beta := decodeBodyAt[struct {
			Workspaces []identity.Workspace `json:"workspaces"`
		}](t, env.doWithToken(http.MethodGet, "/v1/workspaces", fxB.Token, nil), http.StatusOK)
		if len(beta.Workspaces) != 1 || beta.Workspaces[0].ID != fxB.Workspace.ID {
			t.Fatalf("org2 workspaces = %+v", beta.Workspaces)
		}
	})

	t.Run("principals list scoped", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/principals", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-principals",
		}, nil)
		if rec.Header().Get("X-Request-ID") != "req-panel-principals" {
			t.Fatalf("X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		list := decodeBodyAt[struct {
			Principals    []identity.Principal    `json:"principals"`
			AgentProfiles []identity.AgentProfile `json:"agent_profiles"`
		}](t, rec, http.StatusOK)
		if list.Principals == nil || len(list.Principals) != 3 {
			t.Fatalf("principals = %#v", list.Principals)
		}
		seen := map[string]string{}
		for _, p := range list.Principals {
			if p.OrgID != fx.Org.ID {
				t.Fatalf("foreign principal leaked: %+v", p)
			}
			seen[p.ID] = p.Kind
		}
		if seen[fx.Owner.ID] != "human" || seen[humanPrincipal.ID] != "human" || seen[agentPrincipal.ID] != "agent" {
			t.Fatalf("principals = %+v", list.Principals)
		}
		if list.AgentProfiles == nil || len(list.AgentProfiles) != 1 {
			t.Fatalf("agent_profiles = %#v", list.AgentProfiles)
		}
		ap := list.AgentProfiles[0]
		if ap.OrgID != fx.Org.ID || ap.PrincipalID != agentPrincipal.ID || ap.Provider != "test" || ap.Model != "test-model" {
			t.Fatalf("agent_profile = %+v", ap)
		}

		beta := decodeBodyAt[struct {
			Principals    []identity.Principal    `json:"principals"`
			AgentProfiles []identity.AgentProfile `json:"agent_profiles"`
		}](t, env.doWithToken(http.MethodGet, "/v1/principals", fxB.Token, nil), http.StatusOK)
		if len(beta.Principals) != 1 || beta.Principals[0].ID != fxB.Owner.ID {
			t.Fatalf("org2 principals = %+v", beta.Principals)
		}
		if beta.AgentProfiles == nil || len(beta.AgentProfiles) != 0 {
			t.Fatalf("org2 agent_profiles = %#v, want empty non-nil slice", beta.AgentProfiles)
		}
	})

	t.Run("tokens list is public metadata only and scoped", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/tokens", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-tokens",
		}, nil)
		if rec.Header().Get("X-Request-ID") != "req-panel-tokens" {
			t.Fatalf("X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		body := rec.Body.String()
		for _, secret := range []string{agentIssued.Plain, humanIssued.Plain, fx.Token, fxB.Token} {
			if strings.Contains(body, secret) {
				t.Fatalf("tokens response leaked a plaintext token")
			}
		}
		for _, forbidden := range []string{`"hash"`, `"token_hash"`, `"plain"`, `"secret"`} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("tokens response contains forbidden field %s", forbidden)
			}
		}
		var raw struct {
			Tokens []map[string]any `json:"tokens"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode raw tokens: %v", err)
		}
		if raw.Tokens == nil || len(raw.Tokens) < 3 {
			t.Fatalf("tokens raw = %#v", raw.Tokens)
		}

		list := decodeBodyAt[struct {
			Tokens []identity.TokenMetadata `json:"tokens"`
		}](t, rec, http.StatusOK)
		seenLabels := map[string]bool{}
		seenIDs := map[string]bool{}
		for _, tok := range list.Tokens {
			if tok.OrgID != fx.Org.ID {
				t.Fatalf("foreign token leaked: %+v", tok)
			}
			seenLabels[tok.Label] = true
			seenIDs[tok.ID] = true
		}
		if !seenLabels["panel-agent-token"] || !seenLabels["panel-human-token"] ||
			!seenIDs[agentIssued.Token.ID] || !seenIDs[humanIssued.Token.ID] {
			t.Fatalf("tokens = %+v", list.Tokens)
		}

		beta := decodeBodyAt[struct {
			Tokens []identity.TokenMetadata `json:"tokens"`
		}](t, env.doWithToken(http.MethodGet, "/v1/tokens", fxB.Token, nil), http.StatusOK)
		if len(beta.Tokens) != 1 || beta.Tokens[0].OrgID != fxB.Org.ID {
			t.Fatalf("org2 tokens = %+v", beta.Tokens)
		}
	})

	var blockA, blockB governance.ConfirmationRecord
	t.Run("pending confirmations filtered and scoped", func(t *testing.T) {
		blockA = decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations", fx.Token, map[string]any{
			"project_id":     fx.Project.ID,
			"action_type":    "delete_file",
			"action_digest":  "sha256:pending-a",
			"target_type":    "file",
			"target_id":      "a.yaml",
			"target_version": "1",
			"execution_mode": "interactive",
		}), http.StatusCreated)
		blockB = decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations", fx.Token, map[string]any{
			"project_id":     extraProject.ID,
			"action_type":    "delete_file",
			"action_digest":  "sha256:pending-b",
			"target_type":    "file",
			"target_id":      "b.yaml",
			"target_version": "1",
			"execution_mode": "interactive",
		}), http.StatusCreated)
		// Recorded-for-review (turbo) confirmations must not appear in pending.
		decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations", agentIssued.Plain, map[string]any{
			"project_id":     fx.Project.ID,
			"action_type":    "drop_table",
			"action_digest":  "sha256:turbo-review",
			"target_type":    "table",
			"target_id":      "sessions",
			"target_version": "1",
			"execution_mode": "interactive",
			"mode_source":    "declared",
		}), http.StatusCreated)
		decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations", fxB.Token, map[string]any{
			"project_id":     fxB.Project.ID,
			"action_type":    "delete_file",
			"action_digest":  "sha256:pending-beta",
			"target_type":    "file",
			"target_id":      "beta.yaml",
			"target_version": "1",
			"execution_mode": "interactive",
		}), http.StatusCreated)

		rec := env.do(http.MethodGet, "/v1/confirmations/pending", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-pending",
		}, nil)
		if rec.Header().Get("X-Request-ID") != "req-panel-pending" {
			t.Fatalf("X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		all := decodeBodyAt[struct {
			Confirmations []governance.ConfirmationRecord `json:"confirmations"`
		}](t, rec, http.StatusOK)
		if all.Confirmations == nil || len(all.Confirmations) != 2 {
			t.Fatalf("pending = %#v", all.Confirmations)
		}
		seen := map[string]bool{}
		for _, c := range all.Confirmations {
			if c.OrgID != fx.Org.ID || c.State != "awaiting_confirmation" || !c.RequiresBlocking {
				t.Fatalf("unexpected pending confirmation: %+v", c)
			}
			seen[c.ID] = true
		}
		if !seen[blockA.ID] || !seen[blockB.ID] {
			t.Fatalf("pending missing expected ids: %+v", all.Confirmations)
		}

		byProject := decodeBodyAt[struct {
			Confirmations []governance.ConfirmationRecord `json:"confirmations"`
		}](t, env.doWithToken(http.MethodGet, "/v1/confirmations/pending?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(byProject.Confirmations) != 1 || byProject.Confirmations[0].ID != blockA.ID {
			t.Fatalf("pending project filter = %+v", byProject.Confirmations)
		}

		beta := decodeBodyAt[struct {
			Confirmations []governance.ConfirmationRecord `json:"confirmations"`
		}](t, env.doWithToken(http.MethodGet, "/v1/confirmations/pending", fxB.Token, nil), http.StatusOK)
		if len(beta.Confirmations) != 1 || beta.Confirmations[0].OrgID != fxB.Org.ID {
			t.Fatalf("org2 pending = %+v", beta.Confirmations)
		}

		foreign := env.doWithToken(http.MethodGet, "/v1/confirmations/pending?project_id="+fxB.Project.ID, fx.Token, nil)
		assertError(t, foreign, http.StatusNotFound, "not_found", "")
		foreignReverse := env.doWithToken(http.MethodGet, "/v1/confirmations/pending?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, foreignReverse, http.StatusNotFound, "not_found", "")
	})

	var lessonA1, lessonA2, rejectedA learning.Lesson
	t.Run("proposed lessons filtered and scoped", func(t *testing.T) {
		lessonA1 = decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/lessons", fx.Token, map[string]any{
			"title": "Alpha lesson one", "rule": "r1", "condition": "c1", "evidence": []string{"e1"},
		}), http.StatusCreated)
		lessonA2 = decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/projects/"+extraProject.ID+"/lessons", fx.Token, map[string]any{
			"title": "Alpha lesson two", "rule": "r2", "condition": "c2", "evidence": []string{"e2"},
		}), http.StatusCreated)
		rejectedA = decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/lessons", fx.Token, map[string]any{
			"title": "Alpha rejected", "rule": "r3", "condition": "c3", "evidence": []string{"e3"},
		}), http.StatusCreated)
		_, panelReviewerToken := env.createHumanTokenWithRole(fx.Token, "Panel Reviewer", "admin")
		decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/lessons/"+rejectedA.ID+"/review", panelReviewerToken, map[string]any{
			"decision": "reject", "note": "not useful",
		}), http.StatusOK)
		betaLesson := decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/projects/"+fxB.Project.ID+"/lessons", fxB.Token, map[string]any{
			"title": "Beta lesson", "rule": "rb", "condition": "cb", "evidence": []string{"eb"},
		}), http.StatusCreated)

		rec := env.do(http.MethodGet, "/v1/lessons/proposed", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-proposed",
		}, nil)
		if rec.Header().Get("X-Request-ID") != "req-panel-proposed" {
			t.Fatalf("X-Request-ID = %q", rec.Header().Get("X-Request-ID"))
		}
		all := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, rec, http.StatusOK)
		if all.Lessons == nil || len(all.Lessons) != 2 {
			t.Fatalf("proposed = %#v", all.Lessons)
		}
		seen := map[string]bool{}
		for _, l := range all.Lessons {
			if l.OrgID != fx.Org.ID || l.Status != "proposed" {
				t.Fatalf("unexpected proposed lesson: %+v", l)
			}
			seen[l.ID] = true
		}
		if !seen[lessonA1.ID] || !seen[lessonA2.ID] {
			t.Fatalf("proposed missing expected ids: %+v", all.Lessons)
		}

		byProject := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(byProject.Lessons) != 1 || byProject.Lessons[0].ID != lessonA1.ID {
			t.Fatalf("proposed project filter = %+v", byProject.Lessons)
		}

		beta := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, env.doWithToken(http.MethodGet, "/v1/lessons/proposed", fxB.Token, nil), http.StatusOK)
		if len(beta.Lessons) != 1 || beta.Lessons[0].ID != betaLesson.ID || beta.Lessons[0].OrgID != fxB.Org.ID {
			t.Fatalf("org2 proposed = %+v", beta.Lessons)
		}

		foreign := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fxB.Project.ID, fx.Token, nil)
		assertError(t, foreign, http.StatusNotFound, "not_found", "")
		foreignReverse := env.doWithToken(http.MethodGet, "/v1/lessons/proposed?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, foreignReverse, http.StatusNotFound, "not_found", "")

		_, betaReviewerToken := env.createHumanTokenWithRole(fxB.Token, "Beta Panel Reviewer", "admin")
		decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/lessons/"+betaLesson.ID+"/review", betaReviewerToken, map[string]any{
			"decision": "reject", "note": "none",
		}), http.StatusOK)
		emptyRec := env.doWithToken(http.MethodGet, "/v1/lessons/proposed", fxB.Token, nil)
		if !strings.Contains(emptyRec.Body.String(), `"lessons":[]`) {
			t.Fatalf("empty proposed list not non-null: %s", emptyRec.Body.String())
		}
	})

	t.Run("query validation", func(t *testing.T) {
		cases := []struct {
			target string
			token  string
		}{
			{"/v1/workspaces?foo=bar", fx.Token},
			{"/v1/principals?workspace_id=" + fx.Workspace.ID, fx.Token},
			{"/v1/tokens?limit=0", fx.Token},
			{"/v1/confirmations/pending?foo=bar", fx.Token},
			{"/v1/confirmations/pending?project_id=%zz", fx.Token},
			{"/v1/confirmations/pending?project_id=a&project_id=b", fx.Token},
			{"/v1/confirmations/pending?project_id=bad;x=y", fx.Token},
			{"/v1/lessons/proposed?foo=bar", fx.Token},
			{"/v1/lessons/proposed?project_id=%zz", fx.Token},
			{"/v1/lessons/proposed?project_id=a&project_id=b", fx.Token},
			{"/v1/lessons/proposed?workspace_id=" + fx.Workspace.ID, fx.Token},
			{"/v1/lessons/proposed?project_id=" + fx.Project.ID + "&workspace_id=" + fx.Workspace.ID, fx.Token},
		}
		for _, tc := range cases {
			rec := env.do(http.MethodGet, tc.target, map[string]string{
				"Authorization": "Bearer " + tc.token,
				"X-Request-ID":  "req-panel-bad-query",
			}, nil)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "req-panel-bad-query")
		}
	})

	t.Run("method mismatch is JSON 405", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/confirmations/pending", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-panel-405",
		}, nil)
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "req-panel-405")
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}
	})
}

func TestPanelListNilServicesFailClosed(t *testing.T) {
	env := newTestEnv(t, func(opts *api.Options) {
		opts.Governance = nil
		opts.Learning = nil
	})
	fx := env.newProjectFixture("Panel Nil")

	for _, target := range []string{"/v1/confirmations/pending", "/v1/lessons/proposed"} {
		rec := env.doWithToken(http.MethodGet, target, fx.Token, nil)
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	}

	// Identity-backed list routes remain available; mutations that need the
	// nil services fail closed through their own handlers.
	rec := env.doWithToken(http.MethodGet, "/v1/workspaces", fx.Token, nil)
	assertStatus(t, rec, http.StatusOK)

	envNilIdentity := newTestEnv(t, func(opts *api.Options) {
		opts.Identity = nil
	})
	for _, target := range []string{"/v1/workspaces", "/v1/principals", "/v1/tokens", "/v1/confirmations/pending", "/v1/lessons/proposed"} {
		rec := envNilIdentity.doWithToken(http.MethodGet, target, "some-token", nil)
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	}
}
