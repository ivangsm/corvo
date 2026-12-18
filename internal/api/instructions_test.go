package api_test

import (
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/instructions"
)

func TestInstructionsAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Instructions Alpha")

	if rec := env.do(http.MethodPost, "/v1/instructions", nil, map[string]any{
		"scope": "org", "title": "x", "body": "y",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create status = %d, want 401", rec.Code)
	}

	var orgInstr, projectInstr instructions.Instruction
	t.Run("create effective list and ack", func(t *testing.T) {
		orgInstr = decodeBodyAt[instructions.Instruction](t,
			env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
				"scope":    "org",
				"title":    "Org rule",
				"body":     "Always write tests.",
				"priority": "normal",
			}), http.StatusCreated)
		if orgInstr.OrgID != fx.Org.ID || orgInstr.Scope != instructions.ScopeOrg ||
			orgInstr.Status != "active" || orgInstr.Version != 1 || orgInstr.Priority != instructions.PriorityNormal ||
			orgInstr.CreatedBy != fx.Owner.ID {
			t.Fatalf("org instruction = %+v", orgInstr)
		}

		projectInstr = decodeBodyAt[instructions.Instruction](t,
			env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
				"scope":      "project",
				"project_id": fx.Project.ID,
				"title":      "Project rule",
				"body":       "Run integration tests against SurrealDB.",
				"priority":   "high",
			}), http.StatusCreated)
		if projectInstr.ProjectID == nil || *projectInstr.ProjectID != fx.Project.ID ||
			projectInstr.WorkspaceID == nil || *projectInstr.WorkspaceID != fx.Workspace.ID {
			t.Fatalf("project instruction = %+v", projectInstr)
		}

		expired := decodeBodyAt[instructions.Instruction](t,
			env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
				"scope":      "org",
				"title":      "Expired rule",
				"body":       "Expired body.",
				"priority":   "critical",
				"expires_at": "2020-01-01T00:00:00Z",
			}), http.StatusCreated)
		if expired.ExpiresAt == nil {
			t.Fatalf("expired instruction missing expires_at: %+v", expired)
		}

		list := decodeBodyAt[struct {
			Instructions []instructions.EffectiveInstruction `json:"instructions"`
		}](t, env.doWithToken(http.MethodGet, "/v1/instructions/effective?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(list.Instructions) != 2 {
			t.Fatalf("effective instructions len = %d, want 2: %+v", len(list.Instructions), list.Instructions)
		}
		if list.Instructions[0].Instruction.ID != projectInstr.ID || list.Instructions[0].PrecedenceRank != 1 ||
			list.Instructions[1].Instruction.ID != orgInstr.ID || list.Instructions[1].PrecedenceRank != 2 {
			t.Fatalf("effective order = %+v", list.Instructions)
		}

		ack := decodeBodyAt[instructions.Acknowledgement](t,
			env.doWithToken(http.MethodPost, "/v1/instructions/"+orgInstr.ID+"/ack", fx.Token, nil), http.StatusCreated)
		if ack.InstructionID != orgInstr.ID || ack.PrincipalID != fx.Owner.ID || ack.AcknowledgedAt == "" {
			t.Fatalf("ack = %+v", ack)
		}
		ackAgain := decodeBodyAt[instructions.Acknowledgement](t,
			env.doWithToken(http.MethodPost, "/v1/instructions/"+orgInstr.ID+"/ack", fx.Token, nil), http.StatusCreated)
		if ackAgain.ID != ack.ID || ackAgain.AcknowledgedAt != ack.AcknowledgedAt {
			t.Fatalf("idempotent ack = %+v, want %+v", ackAgain, ack)
		}
	})

	t.Run("update version and stale check", func(t *testing.T) {
		updated := decodeBodyAt[instructions.Instruction](t,
			env.doWithToken(http.MethodPut, "/v1/instructions/"+projectInstr.ID, fx.Token, map[string]any{
				"expected_version": 1,
				"title":            "Project rule v2",
				"body":             "Run all tests.",
				"priority":         "critical",
				"status":           "active",
			}), http.StatusOK)
		if updated.Version != 2 || updated.Title != "Project rule v2" ||
			updated.Priority != instructions.PriorityCritical || updated.Status != "active" {
			t.Fatalf("updated instruction = %+v", updated)
		}
		stale := env.doWithToken(http.MethodPut, "/v1/instructions/"+projectInstr.ID, fx.Token, map[string]any{
			"expected_version": 1,
			"title":            "stale",
			"body":             "stale body",
			"priority":         "low",
		})
		errPayload := assertError(t, stale, http.StatusConflict, "stale_revision", "")
		if errPayload.Details["current_version"] != float64(2) {
			t.Fatalf("stale update details = %v", errPayload.Details)
		}

		missingTitle := env.doWithToken(http.MethodPut, "/v1/instructions/"+projectInstr.ID, fx.Token, map[string]any{
			"expected_version": 2,
			"body":             "body only",
			"priority":         "low",
		})
		assertError(t, missingTitle, http.StatusBadRequest, "invalid_argument", "")

		badExpiry := env.doWithToken(http.MethodPut, "/v1/instructions/"+projectInstr.ID, fx.Token, map[string]any{
			"expected_version": 2,
			"title":            "t",
			"body":             "b",
			"priority":         "low",
			"expires_at":       "tomorrow",
		})
		assertError(t, badExpiry, http.StatusBadRequest, "invalid_argument", "")

		// Archive via update and confirm it leaves the effective list.
		archived := decodeBodyAt[instructions.Instruction](t,
			env.doWithToken(http.MethodPut, "/v1/instructions/"+projectInstr.ID, fx.Token, map[string]any{
				"expected_version": 2,
				"title":            "Project rule v3",
				"body":             "Archived.",
				"priority":         "low",
				"status":           "archived",
			}), http.StatusOK)
		if archived.Version != 3 || archived.Status != "archived" {
			t.Fatalf("archived instruction = %+v", archived)
		}
		list := decodeBodyAt[struct {
			Instructions []instructions.EffectiveInstruction `json:"instructions"`
		}](t, env.doWithToken(http.MethodGet, "/v1/instructions/effective?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(list.Instructions) != 1 || list.Instructions[0].Instruction.ID != orgInstr.ID {
			t.Fatalf("effective after archive = %+v", list.Instructions)
		}
	})

	t.Run("validation scope and cross org", func(t *testing.T) {
		badScope := env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
			"scope":      "org",
			"project_id": fx.Project.ID,
			"title":      "bad",
			"body":       "bad",
		})
		assertError(t, badScope, http.StatusBadRequest, "invalid_argument", "")

		unknownScope := env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
			"scope": "global", "title": "bad", "body": "bad",
		})
		assertError(t, unknownScope, http.StatusBadRequest, "invalid_argument", "")

		badExpiry := env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
			"scope": "org", "title": "bad", "body": "bad", "expires_at": "nope",
		})
		assertError(t, badExpiry, http.StatusBadRequest, "invalid_argument", "")

		fxB := env.newProjectFixture("Instructions Beta")
		foreign := env.doWithToken(http.MethodPost, "/v1/instructions", fx.Token, map[string]any{
			"scope":      "project",
			"project_id": fxB.Project.ID,
			"title":      "foreign",
			"body":       "foreign",
		})
		assertError(t, foreign, http.StatusNotFound, "not_found", "")

		foreignList := env.doWithToken(http.MethodGet, "/v1/instructions/effective?project_id="+fxB.Project.ID, fx.Token, nil)
		assertError(t, foreignList, http.StatusNotFound, "not_found", "")

		missingAck := env.doWithToken(http.MethodPost, "/v1/instructions/ins_00000000000000000000000000000000/ack", fx.Token, nil)
		assertError(t, missingAck, http.StatusNotFound, "not_found", "")
	})
}
