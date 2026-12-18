package api_test

import (
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/identity"
)

func TestGovernanceAPIFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Governance Alpha")

	if rec := env.do(http.MethodGet, "/v1/conflicts", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated conflicts status = %d, want 401", rec.Code)
	}

	agent := decodeBodyAt[createPrincipalResponse](t, env.doWithToken(http.MethodPost, "/v1/principals", fx.Token, map[string]any{
		"kind":         "agent",
		"display_name": "Governance Agent",
		"agent_parameters": map[string]any{
			"provider":       "test",
			"model":          "test-model",
			"execution_mode": "turbo",
		},
	}), http.StatusCreated).Principal
	agentToken := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", fx.Token, map[string]any{
		"label": "agent",
	}), http.StatusCreated).Plain

	var conflict governance.ConflictRecord
	t.Run("open conflict resolve and pending list", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, "/v1/conflicts", agentToken, map[string]any{
			"kind":       "memory",
			"scope":      "project",
			"project_id": fx.Project.ID,
			"contenders": []map[string]any{
				{"source": "memory:runbook", "scope": "project", "author": "owner", "consequence": "old rollout"},
				{"source": "instruction:deploy", "scope": "project", "author": "ops", "consequence": "mandated canary"},
			},
		})
		conflict = decodeBodyAt[governance.ConflictRecord](t, rec, http.StatusCreated)
		if conflict.State != "open" || conflict.Kind != "memory" || conflict.Scope != "project" ||
			conflict.RequesterPrincipalID != agent.ID || conflict.RequesterKind != "agent" ||
			conflict.ProjectID == nil || *conflict.ProjectID != fx.Project.ID ||
			len(conflict.Contenders) != 2 {
			t.Fatalf("conflict = %+v", conflict)
		}

		pending := decodeBodyAt[struct {
			Conflicts []governance.ConflictRecord `json:"conflicts"`
		}](t, env.doWithToken(http.MethodGet, "/v1/conflicts?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(pending.Conflicts) != 1 || pending.Conflicts[0].ID != conflict.ID {
			t.Fatalf("pending conflicts = %+v", pending.Conflicts)
		}

		agentResolve := env.doWithToken(http.MethodPost, "/v1/conflicts/"+conflict.ID+"/resolve", agentToken, map[string]any{
			"state":  "resolved_by_user",
			"reason": "agent cannot resolve as user",
		})
		assertError(t, agentResolve, http.StatusForbidden, "forbidden", "")

		resolved := decodeBodyAt[governance.ConflictRecord](t, env.doWithToken(http.MethodPost, "/v1/conflicts/"+conflict.ID+"/resolve", fx.Token, map[string]any{
			"state":  "resolved_by_user",
			"reason": "human confirmed canary instruction",
		}), http.StatusOK)
		if resolved.State != "resolved_by_user" || resolved.ResolutionActorPrincipalID == nil ||
			*resolved.ResolutionActorPrincipalID != fx.Owner.ID || resolved.ResolvedAt == nil ||
			resolved.ResolutionReason == nil || *resolved.ResolutionReason != "human confirmed canary instruction" {
			t.Fatalf("resolved conflict = %+v", resolved)
		}

		pendingRec := env.doWithToken(http.MethodGet, "/v1/conflicts?project_id="+fx.Project.ID, fx.Token, nil)
		empty := decodeBodyAt[struct {
			Conflicts []governance.ConflictRecord `json:"conflicts"`
		}](t, pendingRec, http.StatusOK)
		if empty.Conflicts == nil || len(empty.Conflicts) != 0 {
			t.Fatalf("pending after resolve = %#v", empty.Conflicts)
		}

		again := env.doWithToken(http.MethodPost, "/v1/conflicts/"+conflict.ID+"/resolve", fx.Token, map[string]any{
			"state":  "resolved_by_user",
			"reason": "again",
		})
		assertError(t, again, http.StatusConflict, "conflict", "")
	})

	t.Run("policy floor blocks requester fallback", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, "/v1/conflicts", agentToken, map[string]any{
			"kind":                   "policy",
			"scope":                  "project",
			"project_id":             fx.Project.ID,
			"policy_floor_applied":   "platform-security",
			"contenders":             []map[string]any{{"source": "policy:safety", "scope": "org", "author": "owner"}},
			"requester_principal_id": fx.Owner.ID,
			"requester_kind":         "human",
			"automated":              true,
		})
		c := decodeBodyAt[governance.ConflictRecord](t, rec, http.StatusCreated)
		if c.RequesterPrincipalID != agent.ID || c.RequesterKind != "agent" || !c.Automated {
			t.Fatalf("conflict with spoofed requester body = %+v", c)
		}
		fallback := env.doWithToken(http.MethodPost, "/v1/conflicts/"+c.ID+"/resolve", agentToken, map[string]any{
			"state":  "auto_resolved_requester",
			"reason": "requester wins",
		})
		assertError(t, fallback, http.StatusConflict, "conflict", "")
		blocked := decodeBodyAt[governance.ConflictRecord](t, env.doWithToken(http.MethodPost, "/v1/conflicts/"+c.ID+"/resolve", fx.Token, map[string]any{
			"state":  "expired_blocked",
			"reason": "no human decision before deadline",
		}), http.StatusOK)
		if blocked.State != "expired_blocked" {
			t.Fatalf("blocked conflict = %+v", blocked)
		}
	})

	var blocking governance.ConfirmationRecord
	t.Run("interactive confirmation self approval rejected and decided by other principal", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, "/v1/confirmations", fx.Token, map[string]any{
			"project_id":     fx.Project.ID,
			"action_type":    "delete_file",
			"action_digest":  "sha256:abc123",
			"target_type":    "file",
			"target_id":      "payments.yaml",
			"target_version": "3",
			"execution_mode": "interactive",
		})
		blocking = decodeBodyAt[governance.ConfirmationRecord](t, rec, http.StatusCreated)
		if blocking.State != "awaiting_confirmation" || !blocking.RequiresBlocking ||
			blocking.RequesterPrincipalID != fx.Owner.ID || blocking.RequesterKind != "human" ||
			blocking.ExecutionMode != "interactive" || blocking.ModeSource != "verified" {
			t.Fatalf("blocking confirmation = %+v", blocking)
		}

		self := env.doWithToken(http.MethodPost, "/v1/confirmations/"+blocking.ID+"/decision", fx.Token, map[string]any{
			"approve": true,
		})
		assertError(t, self, http.StatusForbidden, "forbidden", "")

		denyNoReason := env.doWithToken(http.MethodPost, "/v1/confirmations/"+blocking.ID+"/decision", fx.Token, map[string]any{
			"approve": false,
		})
		assertError(t, denyNoReason, http.StatusBadRequest, "invalid_argument", "")

		approver, approverToken := env.createHumanTokenWithRole(fx.Token, "Approver Human", "admin")
		decided := decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations/"+blocking.ID+"/decision", approverToken, map[string]any{
			"approve": true,
			"reason":  "approved by reviewer",
		}), http.StatusOK)
		if decided.State != "approved" || decided.ApproverPrincipalID == nil ||
			*decided.ApproverPrincipalID != approver.ID || decided.DecidedAt == nil {
			t.Fatalf("decided confirmation = %+v", decided)
		}
		again := env.doWithToken(http.MethodPost, "/v1/confirmations/"+blocking.ID+"/decision", approverToken, map[string]any{
			"approve": true,
		})
		assertError(t, again, http.StatusConflict, "conflict", "")
	})

	var recorded governance.ConfirmationRecord
	t.Run("turbo confirmation review queue and review", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, "/v1/confirmations", agentToken, map[string]any{
			"project_id":     fx.Project.ID,
			"action_type":    "drop_table",
			"action_digest":  "sha256:def456",
			"target_type":    "table",
			"target_id":      "sessions",
			"target_version": "1",
			"execution_mode": "interactive",
			"mode_source":    "declared",
		})
		recorded = decodeBodyAt[governance.ConfirmationRecord](t, rec, http.StatusCreated)
		if recorded.State != "recorded_for_review" || recorded.RequiresBlocking ||
			recorded.ReviewState == nil || *recorded.ReviewState != "pending_review" ||
			recorded.ExecutionMode != "turbo" || recorded.ModeSource != "verified" {
			t.Fatalf("recorded confirmation = %+v", recorded)
		}

		queue := decodeBodyAt[struct {
			Confirmations []governance.ConfirmationRecord `json:"confirmations"`
		}](t, env.doWithToken(http.MethodGet, "/v1/confirmations/review-queue?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(queue.Confirmations) != 1 || queue.Confirmations[0].ID != recorded.ID {
			t.Fatalf("review queue = %+v", queue.Confirmations)
		}

		decideNonBlocking := env.doWithToken(http.MethodPost, "/v1/confirmations/"+recorded.ID+"/decision", fx.Token, map[string]any{
			"approve": true,
		})
		assertError(t, decideNonBlocking, http.StatusConflict, "conflict", "")

		reviewed := decodeBodyAt[governance.ConfirmationRecord](t, env.doWithToken(http.MethodPost, "/v1/confirmations/"+recorded.ID+"/review", fx.Token, map[string]any{
			"notes": "reviewed post-hoc",
		}), http.StatusOK)
		if reviewed.State != "reviewed" || reviewed.ReviewState == nil || *reviewed.ReviewState != "reviewed" ||
			reviewed.ReviewActorPrincipalID == nil || *reviewed.ReviewActorPrincipalID != fx.Owner.ID ||
			reviewed.ReviewNotes == nil || *reviewed.ReviewNotes != "reviewed post-hoc" {
			t.Fatalf("reviewed confirmation = %+v", reviewed)
		}

		queueRec := env.doWithToken(http.MethodGet, "/v1/confirmations/review-queue?project_id="+fx.Project.ID, fx.Token, nil)
		empty := decodeBodyAt[struct {
			Confirmations []governance.ConfirmationRecord `json:"confirmations"`
		}](t, queueRec, http.StatusOK)
		if empty.Confirmations == nil || len(empty.Confirmations) != 0 {
			t.Fatalf("review queue after review = %#v", empty.Confirmations)
		}

		reviewAgain := env.doWithToken(http.MethodPost, "/v1/confirmations/"+recorded.ID+"/review", fx.Token, map[string]any{"notes": "again"})
		assertError(t, reviewAgain, http.StatusConflict, "conflict", "")
	})

	t.Run("validation scope and cross org", func(t *testing.T) {
		badModeSource := env.doWithToken(http.MethodPost, "/v1/confirmations", fx.Token, map[string]any{
			"action_type":    "delete",
			"action_digest":  "sha256:x",
			"target_type":    "file",
			"target_id":      "f",
			"target_version": "1",
			"execution_mode": "auto",
			"mode_source":    "guessed",
		})
		assertError(t, badModeSource, http.StatusBadRequest, "invalid_argument", "")

		badExpiry := env.doWithToken(http.MethodPost, "/v1/confirmations", fx.Token, map[string]any{
			"action_type":    "delete",
			"action_digest":  "sha256:x",
			"target_type":    "file",
			"target_id":      "f",
			"target_version": "1",
			"execution_mode": "auto",
			"expires_at":     "later",
		})
		assertError(t, badExpiry, http.StatusBadRequest, "invalid_argument", "")

		badConflict := env.doWithToken(http.MethodPost, "/v1/conflicts", fx.Token, map[string]any{
			"kind": "memory", "scope": "org", "contenders": []any{},
		})
		assertError(t, badConflict, http.StatusBadRequest, "invalid_argument", "")

		fxB := env.newProjectFixture("Governance Beta")
		foreignList := env.doWithToken(http.MethodGet, "/v1/conflicts?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, foreignList, http.StatusNotFound, "not_found", "")
		foreignQueue := env.doWithToken(http.MethodGet, "/v1/confirmations/review-queue?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, foreignQueue, http.StatusNotFound, "not_found", "")
		foreignDecision := env.doWithToken(http.MethodPost, "/v1/confirmations/"+blocking.ID+"/decision", fxB.Token, map[string]any{"approve": true})
		assertError(t, foreignDecision, http.StatusNotFound, "not_found", "")
	})
}
