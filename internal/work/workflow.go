package work

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
)

// validateWorkflowDefinition trims names and validates the state machine:
// at least one state, unique nonblank state names, WIP limits nil or >= 1, an
// existing initial state, transitions referencing existing states, no self
// transitions, and no duplicate (from, to) pairs.
func validateWorkflowDefinition(def WorkflowDefinition) (WorkflowDefinition, error) {
	if len(def.States) == 0 {
		return WorkflowDefinition{}, apperr.Invalid("workflow definition must contain at least one state")
	}
	normalized := WorkflowDefinition{
		States:      make([]StateDef, 0, len(def.States)),
		Transitions: make([]TransitionDef, 0, len(def.Transitions)),
	}
	initial, err := cleanRequired("initial_state", def.InitialState, maxStateNameLength)
	if err != nil {
		return WorkflowDefinition{}, err
	}
	normalized.InitialState = initial

	stateNames := make(map[string]struct{}, len(def.States))
	for i, raw := range def.States {
		name, err := cleanRequired(fmt.Sprintf("states[%d].name", i), raw.Name, maxStateNameLength)
		if err != nil {
			return WorkflowDefinition{}, err
		}
		if _, exists := stateNames[name]; exists {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("state %q is duplicated", name))
		}
		if raw.WIPLimit != nil && *raw.WIPLimit < 1 {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("state %q wip_limit must be at least 1", name))
		}
		state := StateDef{Name: name}
		if raw.WIPLimit != nil {
			limit := *raw.WIPLimit
			state.WIPLimit = &limit
		}
		stateNames[name] = struct{}{}
		normalized.States = append(normalized.States, state)
	}
	if _, ok := stateNames[initial]; !ok {
		return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("initial_state %q is not declared in states", initial))
	}

	seenTransitions := make(map[string]struct{}, len(def.Transitions))
	for i, raw := range def.Transitions {
		from, err := cleanRequired(fmt.Sprintf("transitions[%d].from", i), raw.From, maxStateNameLength)
		if err != nil {
			return WorkflowDefinition{}, err
		}
		to, err := cleanRequired(fmt.Sprintf("transitions[%d].to", i), raw.To, maxStateNameLength)
		if err != nil {
			return WorkflowDefinition{}, err
		}
		if _, ok := stateNames[from]; !ok {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("transition from state %q is not declared in states", from))
		}
		if _, ok := stateNames[to]; !ok {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("transition to state %q is not declared in states", to))
		}
		if from == to {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("self transition %q -> %q is not allowed", from, to))
		}
		key := from + "\x00" + to
		if _, exists := seenTransitions[key]; exists {
			return WorkflowDefinition{}, apperr.Invalid(fmt.Sprintf("transition %q -> %q is duplicated", from, to))
		}
		seenTransitions[key] = struct{}{}
		normalized.Transitions = append(normalized.Transitions, TransitionDef{From: from, To: to})
	}
	return normalized, nil
}

// CreateOrUpdateWorkflow validates def and creates or updates the single
// workflow of the project. Every update increments the workflow version and
// appends an immutable workflow_version snapshot; existing tasks keep the
// workflow_version they were created with, while new tasks use the current
// version. The current workflow row stores the latest definition.
func (s *Service) CreateOrUpdateWorkflow(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID, name string, def WorkflowDefinition) (Workflow, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Workflow{}, err
	}
	return s.upsertWorkflow(ctx, actor, meta, orgID, workspaceID, projectID, name, def)
}

func (s *Service) upsertWorkflow(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID, name string, def WorkflowDefinition) (Workflow, error) {
	redactedName, _ := redact.String(name)
	cleanName, err := cleanRequired("name", redactedName, maxWorkflowNameLength)
	if err != nil {
		return Workflow{}, err
	}
	normalizedDef, err := validateWorkflowDefinition(def)
	if err != nil {
		return Workflow{}, err
	}
	definitionJSON, err := encodeDefinition(normalizedDef)
	if err != nil {
		return Workflow{}, err
	}

	var result Workflow
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, workspaceID)
		if err != nil {
			return err
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+workflowProjection+` FROM workflow
				WHERE org_id = $org_id AND project_id = $project_id LIMIT 1;`,
			map[string]any{"org_id": orgID, "project_id": projectID})
		if err != nil {
			return fmt.Errorf("work: read workflow: %w", err)
		}

		created := len(rows) == 0
		var workflowID string
		version := 1
		var workflowRows []map[string]any
		if created {
			workflowID, err = newID(id.PrefixWorkflow)
			if err != nil {
				return err
			}
			workflowRows, err = queryRowsTx(ctx, tx,
				`CREATE workflow SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
					project_id = $project_id, name = $name, version = $version,
					definition_json = $definition_json RETURN AFTER;`,
				map[string]any{
					"id":              workflowID,
					"org_id":          orgID,
					"workspace_id":    resolvedWorkspace,
					"project_id":      projectID,
					"name":            cleanName,
					"version":         version,
					"definition_json": definitionJSON,
				})
			if err != nil {
				return fmt.Errorf("work: create workflow: %w", err)
			}
		} else {
			existing, err := decodeWorkflow(rows[0])
			if err != nil {
				return err
			}
			workflowID = existing.ID
			version = existing.Version + 1
			workflowRows, err = queryRowsTx(ctx, tx,
				`UPDATE workflow SET workspace_id = $workspace_id, name = $name, version = $version,
					definition_json = $definition_json, updated_at = time::now()
					WHERE id = type::record('workflow', $workflow_id) AND org_id = $org_id AND project_id = $project_id RETURN AFTER;`,
				map[string]any{
					"workflow_id":     workflowID,
					"org_id":          orgID,
					"project_id":      projectID,
					"workspace_id":    resolvedWorkspace,
					"name":            cleanName,
					"version":         version,
					"definition_json": definitionJSON,
				})
			if err != nil {
				return fmt.Errorf("work: update workflow: %w", err)
			}
		}
		if len(workflowRows) != 1 {
			return fmt.Errorf("work: workflow %s not found after upsert", workflowID)
		}
		workflow, err := decodeWorkflow(store.NormalizeRow(workflowRows[0]))
		if err != nil {
			return err
		}

		versionID, err := newID(prefixWorkflowVersion)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE workflow_version SET id = $id, workflow_id = $workflow_id, org_id = $org_id,
				project_id = $project_id, version = $version, definition_json = $definition_json,
				created_by = $created_by;`,
			map[string]any{
				"id":              versionID,
				"workflow_id":     workflowID,
				"org_id":          orgID,
				"project_id":      projectID,
				"version":         version,
				"definition_json": definitionJSON,
				"created_by":      actor.PrincipalID,
			}); err != nil {
			return fmt.Errorf("work: create workflow version: %w", err)
		}

		auditMeta := map[string]any{
			"organization_id":  orgID,
			"workspace_id":     resolvedWorkspace,
			"project_id":       projectID,
			"workflow_id":      workflowID,
			"workflow_name":    cleanName,
			"version":          version,
			"created":          created,
			"state_count":      len(normalizedDef.States),
			"transition_count": len(normalizedDef.Transitions),
		}
		outboxPayload := map[string]any{
			"organization_id": orgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      projectID,
			"workflow_id":     workflowID,
			"name":            cleanName,
			"version":         version,
			"created":         created,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "workflow.upsert",
			ResourceType:     "workflow",
			ResourceID:       workflowID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "workflow.upsert",
				EntityType: "workflow",
				EntityID:   workflowID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = workflow
		return nil
	})
	if err != nil {
		return Workflow{}, err
	}
	return result, nil
}

// DefaultWorkflowName is the name used when a project has no workflow yet.
const DefaultWorkflowName = "Default"

// DefaultWorkflowDefinition is the minimal workflow seeded for projects that
// have none, so task creation works out of the box.
func DefaultWorkflowDefinition() WorkflowDefinition {
	return WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "in_progress"},
			{Name: "done"},
		},
		Transitions: []TransitionDef{
			{From: "todo", To: "in_progress"},
			{From: "in_progress", To: "done"},
			{From: "todo", To: "done"},
		},
	}
}

// EnsureDefaultWorkflow returns the project's workflow, creating the default
// workflow when the project does not have one yet. It is idempotent and does
// not require an admin actor so task creation can seed a missing workflow.
func (s *Service) EnsureDefaultWorkflow(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID string) (Workflow, error) {
	existing, err := s.GetWorkflow(ctx, actor, orgID, projectID)
	if err == nil {
		return existing, nil
	}
	if !apperr.IsCode(err, apperr.CodeNotFound) {
		return Workflow{}, err
	}
	created, createErr := s.upsertWorkflow(ctx, actor, meta, orgID, workspaceID, projectID, DefaultWorkflowName, DefaultWorkflowDefinition())
	if createErr == nil {
		return created, nil
	}
	// A concurrent request may have created the default workflow first.
	if existing, getErr := s.GetWorkflow(ctx, actor, orgID, projectID); getErr == nil {
		return existing, nil
	}
	return Workflow{}, createErr
}

// GetWorkflow returns the current workflow definition for the project.
func (s *Service) GetWorkflow(ctx context.Context, actor events.Actor, orgID, projectID string) (Workflow, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Workflow{}, err
	}
	if err := s.requireStore(); err != nil {
		return Workflow{}, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return Workflow{}, err
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+workflowProjection+` FROM workflow
			WHERE org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return Workflow{}, fmt.Errorf("work: read workflow: %w", err)
	}
	if len(rows) == 0 {
		return Workflow{}, apperr.NotFound("workflow not found")
	}
	return decodeWorkflow(rows[0])
}

// loadWorkflowDefinitionTx reads the immutable workflow_version snapshot that
// governs a task.
func loadWorkflowDefinitionTx(ctx context.Context, tx *store.Tx, orgID, projectID, workflowID string, version int) (WorkflowDefinition, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT definition_json FROM workflow_version
			WHERE org_id = $org_id AND project_id = $project_id
				AND workflow_id = $workflow_id AND version = $version LIMIT 1;`,
		map[string]any{
			"org_id":      orgID,
			"project_id":  projectID,
			"workflow_id": workflowID,
			"version":     version,
		})
	if err != nil {
		return WorkflowDefinition{}, fmt.Errorf("work: read workflow version: %w", err)
	}
	if len(rows) == 0 {
		return WorkflowDefinition{}, fmt.Errorf("work: workflow %s version %d not found", workflowID, version)
	}
	return decodeDefinition(stringValue(rows[0]["definition_json"]))
}

func stateDefinition(def WorkflowDefinition, status string) (StateDef, bool) {
	for _, state := range def.States {
		if state.Name == status {
			return state, true
		}
	}
	return StateDef{}, false
}

// isTerminalState reports whether status is terminal in def. The initial
// state is never treated as terminal; any other declared state with no
// outgoing transition is terminal. This helper defines which tasks ClaimTask
// refuses to claim.
func isTerminalState(def WorkflowDefinition, status string) bool {
	if status == "" || status == def.InitialState {
		return false
	}
	for _, transition := range def.Transitions {
		if transition.From == status {
			return false
		}
	}
	return true
}

func transitionAllowed(def WorkflowDefinition, from, to string) bool {
	for _, transition := range def.Transitions {
		if transition.From == from && transition.To == to {
			return true
		}
	}
	return false
}

// lockWorkflowForWIPTx performs a real write to the project's workflow row so
// concurrent transactions enforcing WIP limits serialize on the same record;
// SurrealDB OCC then rejects all but one writer and the service retries the
// losers against fresh counts. The visible effect is a newer workflow
// updated_at timestamp.
func lockWorkflowForWIPTx(ctx context.Context, tx *store.Tx, orgID, projectID, workflowID string) error {
	if err := tx.Exec(ctx,
		`UPDATE workflow SET updated_at = time::now()
			WHERE id = type::record('workflow', $workflow_id) AND org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"workflow_id": workflowID, "org_id": orgID, "project_id": projectID}); err != nil {
		return fmt.Errorf("work: lock workflow for WIP: %w", err)
	}
	return nil
}

func countTasksInStatusTx(ctx context.Context, tx *store.Tx, orgID, projectID, status string) (int, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT count() AS total FROM task
			WHERE org_id = $org_id AND project_id = $project_id AND status = $status GROUP ALL;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "status": status})
	if err != nil {
		return 0, fmt.Errorf("work: count tasks in status: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	total, err := intValueOrError(rows[0], "total")
	if err != nil {
		return 0, err
	}
	return total, nil
}

// loadCurrentWorkflowDefinitionTx reads the project's current workflow
// definition (the latest published version). WIP limits are project-wide: if
// the current definition sets a limit for a status, tasks pinned to older
// workflow_version snapshots must obey it as well.
func loadCurrentWorkflowDefinitionTx(ctx context.Context, tx *store.Tx, orgID, projectID, workflowID string) (WorkflowDefinition, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT definition_json FROM workflow
			WHERE id = type::record('workflow', $workflow_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"workflow_id": workflowID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return WorkflowDefinition{}, fmt.Errorf("work: read current workflow: %w", err)
	}
	if len(rows) != 1 {
		return WorkflowDefinition{}, fmt.Errorf("work: workflow %s not found", workflowID)
	}
	return decodeDefinition(stringValue(rows[0]["definition_json"]))
}

// effectiveWIPLimit resolves the WIP limit that applies to toStatus. The
// project's current workflow definition is authoritative whenever it declares
// the state (including an explicit removal of the limit, i.e. nil); otherwise
// the task's immutable workflow_version snapshot is used for states that were
// removed from the current definition.
func effectiveWIPLimit(currentDef, snapshotDef WorkflowDefinition, toStatus string) *int {
	if state, ok := stateDefinition(currentDef, toStatus); ok {
		if state.WIPLimit == nil {
			return nil
		}
		limit := *state.WIPLimit
		return &limit
	}
	if state, ok := stateDefinition(snapshotDef, toStatus); ok && state.WIPLimit != nil {
		limit := *state.WIPLimit
		return &limit
	}
	return nil
}

// enforceWIPLimitTx validates the effective WIP limit for toStatus. When a
// limit applies, it acquires the workflow row lock (lockWorkflowForWIPTx) in
// the same transaction and counts all project tasks in that status across every
// workflow version.
func enforceWIPLimitTx(ctx context.Context, tx *store.Tx, orgID, projectID, workflowID string, currentDef, snapshotDef WorkflowDefinition, toStatus string) error {
	if _, ok := stateDefinition(snapshotDef, toStatus); !ok {
		return apperr.Conflict(fmt.Sprintf("state %q is not defined in the task workflow", toStatus))
	}
	limit := effectiveWIPLimit(currentDef, snapshotDef, toStatus)
	if limit == nil {
		return nil
	}
	if err := lockWorkflowForWIPTx(ctx, tx, orgID, projectID, workflowID); err != nil {
		return err
	}
	count, err := countTasksInStatusTx(ctx, tx, orgID, projectID, toStatus)
	if err != nil {
		return err
	}
	if count >= *limit {
		return apperr.Conflict(fmt.Sprintf("WIP limit reached for state %q", toStatus))
	}
	return nil
}

func trimRequired(field, raw string, maxLen int) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", apperr.Invalid(field + " is required")
	}
	return cleanRequired(field, raw, maxLen)
}
