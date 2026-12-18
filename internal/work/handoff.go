package work

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

// RecordHandoff records an immutable handoff for a task under an active lease
// matching leaseID and owned by the acting principal. Outcome must be
// nonblank (at most 50 characters), summary nonblank, and evidence a nonempty
// list of nonblank strings stored as a JSON array.
//
// When Complete is false no status change occurs and the lease remains active.
// When Complete is true, ToStatus is required, must be an allowed transition
// from the task's current status in its workflow_version snapshot, obeys the
// destination WIP limit, clears all lease fields on the task, inserts a
// task_transition row, and records both handoff.record and task.transition
// audit/outbox events. All writes happen in one transaction.
func (s *Service) RecordHandoff(ctx context.Context, actor events.Actor, meta events.Meta, in HandoffInput) (Handoff, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return Handoff{}, err
	}
	taskID, err := cleanRequired("task_id", in.TaskID, 200)
	if err != nil {
		return Handoff{}, err
	}
	leaseID, err := cleanRequired("lease_id", in.LeaseID, 200)
	if err != nil {
		return Handoff{}, err
	}
	outcome, err := cleanRequired("outcome", in.Outcome, maxOutcomeLength)
	if err != nil {
		return Handoff{}, err
	}
	summary, err := cleanRequired("summary", in.Summary, maxHandoffSummaryLen)
	if err != nil {
		return Handoff{}, err
	}
	evidence, evidenceJSON, err := validateEvidence(in.Evidence)
	if err != nil {
		return Handoff{}, err
	}
	toStatus := ""
	if in.Complete {
		toStatus, err = cleanRequired("to_status", in.ToStatus, maxStateNameLength)
		if err != nil {
			return Handoff{}, err
		}
	} else if strings.TrimSpace(in.ToStatus) != "" {
		return Handoff{}, apperr.Invalid("to_status must be empty when complete is false")
	}

	var result Handoff
	err = s.withTx(ctx, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		task, leaseActive, err := selectTaskTx(ctx, tx, in.OrgID, in.ProjectID, taskID)
		if err != nil {
			return err
		}
		def, err := loadWorkflowDefinitionTx(ctx, tx, in.OrgID, in.ProjectID, task.WorkflowID, task.WorkflowVersion)
		if err != nil {
			return err
		}
		if isTerminalState(def, task.Status) {
			return apperr.Conflict("task is in a terminal state")
		}
		if !leaseActive || task.LeaseID == nil || *task.LeaseID != leaseID ||
			task.LeaseOwner == nil || *task.LeaseOwner != actor.PrincipalID {
			return apperr.Conflict("lease lost")
		}

		var transitionID string
		if in.Complete {
			if !transitionAllowed(def, task.Status, toStatus) {
				return apperr.Conflict(fmt.Sprintf("transition from %q to %q is not allowed", task.Status, toStatus))
			}
			destState, ok := stateDefinition(def, toStatus)
			if !ok {
				return fmt.Errorf("work: destination state %q not found in workflow definition", toStatus)
			}
			if destState.WIPLimit != nil {
				if err := lockWorkflowForWIPTx(ctx, tx, in.OrgID, in.ProjectID, task.WorkflowID); err != nil {
					return err
				}
				if err := enforceWIPLimitTx(ctx, tx, in.OrgID, in.ProjectID, def, toStatus); err != nil {
					return err
				}
			}
		}

		handoffID, err := newID(id.PrefixHandoff)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE handoff SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id, task_id = $task_id, lease_id = $lease_id,
				author_principal_id = $author_principal_id, outcome = $outcome,
				summary = $summary, evidence_json = $evidence_json;`,
			map[string]any{
				"id":                  handoffID,
				"org_id":              in.OrgID,
				"workspace_id":        resolvedWorkspace,
				"project_id":          in.ProjectID,
				"task_id":             taskID,
				"lease_id":            leaseID,
				"author_principal_id": actor.PrincipalID,
				"outcome":             outcome,
				"summary":             summary,
				"evidence_json":       string(evidenceJSON),
			}); err != nil {
			return fmt.Errorf("work: create handoff: %w", err)
		}

		if in.Complete {
			if err := tx.Exec(ctx,
				`UPDATE task SET status = $to_status, lease_id = NONE,
					lease_owner_principal_id = NONE, lease_expires_at = NONE, updated_at = time::now()
					WHERE record::id(id) = $task_id AND org_id = $org_id AND project_id = $project_id
						AND status = $from_status AND lease_id = $lease_id
						AND lease_owner_principal_id = $lease_owner;`,
				map[string]any{
					"task_id":     taskID,
					"org_id":      in.OrgID,
					"project_id":  in.ProjectID,
					"from_status": task.Status,
					"to_status":   toStatus,
					"lease_id":    leaseID,
					"lease_owner": actor.PrincipalID,
				}); err != nil {
				return fmt.Errorf("work: complete handoff task transition: %w", err)
			}
			transitionID, err = newID(prefixTaskTransition)
			if err != nil {
				return err
			}
			if err := tx.Exec(ctx,
				`CREATE task_transition SET id = $id, org_id = $org_id, project_id = $project_id,
					task_id = $task_id, from_status = $from_status, to_status = $to_status,
					actor_principal_id = $actor_principal_id, lease_id = $lease_id;`,
				map[string]any{
					"id":                 transitionID,
					"org_id":             in.OrgID,
					"project_id":         in.ProjectID,
					"task_id":            taskID,
					"from_status":        task.Status,
					"to_status":          toStatus,
					"actor_principal_id": actor.PrincipalID,
					"lease_id":           leaseID,
				}); err != nil {
				return fmt.Errorf("work: insert handoff task transition: %w", err)
			}
			checkRows, err := queryRowsTx(ctx, tx,
				`SELECT record::id(id) AS id, status, lease_id FROM task
					WHERE record::id(id) = $task_id AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
				map[string]any{"task_id": taskID, "org_id": in.OrgID, "project_id": in.ProjectID})
			if err != nil {
				return fmt.Errorf("work: verify handoff transition: %w", err)
			}
			if len(checkRows) != 1 || stringValue(checkRows[0]["status"]) != toStatus || checkRows[0]["lease_id"] != nil {
				return fmt.Errorf("work: task %s handoff completion raced with another writer: %w", taskID, errRetryTx)
			}
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+handoffProjection+` FROM handoff
				WHERE record::id(id) = $handoff_id AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
			map[string]any{"handoff_id": handoffID, "org_id": in.OrgID, "project_id": in.ProjectID})
		if err != nil {
			return fmt.Errorf("work: read created handoff: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("work: handoff %s not found after create", handoffID)
		}
		handoff, err := decodeHandoff(rows[0])
		if err != nil {
			return err
		}

		handoffMeta := map[string]any{
			"organization_id":     in.OrgID,
			"workspace_id":        resolvedWorkspace,
			"project_id":          in.ProjectID,
			"task_id":             taskID,
			"handoff_id":          handoffID,
			"lease_id":            leaseID,
			"author_principal_id": actor.PrincipalID,
			"outcome":             outcome,
			"complete":            in.Complete,
			"evidence_count":      len(evidence),
		}
		handoffPayload := map[string]any{
			"organization_id":     in.OrgID,
			"workspace_id":        resolvedWorkspace,
			"project_id":          in.ProjectID,
			"task_id":             taskID,
			"handoff_id":          handoffID,
			"lease_id":            leaseID,
			"author_principal_id": actor.PrincipalID,
			"outcome":             outcome,
			"complete":            in.Complete,
		}
		if in.Complete {
			handoffMeta["to_status"] = toStatus
			handoffPayload["to_status"] = toStatus
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "handoff.record",
			ResourceType:     "handoff",
			ResourceID:       handoffID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         handoffMeta,
			Outbox: &events.OutboxInput{
				EventType:  "handoff.record",
				EntityType: "handoff",
				EntityID:   handoffID,
				Payload:    handoffPayload,
			},
		}); err != nil {
			return err
		}

		if in.Complete {
			transitionMeta := map[string]any{
				"organization_id":  in.OrgID,
				"workspace_id":     resolvedWorkspace,
				"project_id":       in.ProjectID,
				"task_id":          taskID,
				"workflow_id":      task.WorkflowID,
				"workflow_version": task.WorkflowVersion,
				"from_status":      task.Status,
				"to_status":        toStatus,
				"lease_id":         leaseID,
				"rationale":        "",
				"transition_id":    transitionID,
				"handoff_id":       handoffID,
			}
			transitionPayload := map[string]any{
				"organization_id":  in.OrgID,
				"workspace_id":     resolvedWorkspace,
				"project_id":       in.ProjectID,
				"task_id":          taskID,
				"workflow_id":      task.WorkflowID,
				"workflow_version": task.WorkflowVersion,
				"from_status":      task.Status,
				"to_status":        toStatus,
				"lease_id":         leaseID,
				"handoff_id":       handoffID,
			}
			if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
				OrgID:            in.OrgID,
				WorkspaceID:      resolvedWorkspace,
				ProjectID:        in.ProjectID,
				ActorPrincipalID: actor.PrincipalID,
				ActorKind:        actor.Kind,
				Action:           "task.transition",
				ResourceType:     "task",
				ResourceID:       taskID,
				Outcome:          "success",
				RequestID:        meta.RequestID,
				TraceID:          meta.TraceID,
				Metadata:         transitionMeta,
				Outbox: &events.OutboxInput{
					EventType:  "task.transition",
					EntityType: "task",
					EntityID:   taskID,
					Payload:    transitionPayload,
				},
			}); err != nil {
				return err
			}
		}

		result = handoff
		return nil
	})
	if err != nil {
		return Handoff{}, err
	}
	return result, nil
}
