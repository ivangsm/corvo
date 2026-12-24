package learning

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

var (
	validScopes = map[string]struct{}{
		"project":   {},
		"workspace": {},
		"org":       {},
	}
	validMistakeStatuses = map[string]struct{}{
		"open":     {},
		"resolved": {},
		"verified": {},
		"retired":  {},
	}
	allowedMistakeTransitions = map[string]map[string]struct{}{
		"open": {
			"resolved": {},
			"retired":  {},
		},
		"resolved": {
			"verified": {},
			"retired":  {},
			"open":     {},
		},
		"verified": {
			"retired": {},
		},
		"retired": {},
	}
)

func normalizeScope(raw string) (string, error) {
	scope, err := cleanOptionalToken("scope", raw, maxTokenLength)
	if err != nil {
		return "", err
	}
	if scope == "" {
		return "project", nil
	}
	if _, ok := validScopes[scope]; !ok {
		return "", apperr.Invalid("scope must be one of project, workspace, org")
	}
	return scope, nil
}

func validateScopeRequirement(scope, workspaceID, projectID string) error {
	switch scope {
	case "project":
		if projectID == "" {
			return apperr.Invalid("project_id is required for project scope")
		}
	case "workspace":
		if workspaceID == "" {
			return apperr.Invalid("workspace_id is required for workspace scope")
		}
	case "org":
		// Org scope is anchored by org_id; optional workspace/project context is
		// still validated for tenant membership when supplied.
	}
	return nil
}

func ptrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// RecordMistake records an explicit mistake report in status "open". Blank
// Scope defaults to "project"; project scope requires ProjectID, workspace
// scope requires WorkspaceID, and org scope requires only OrgID. All supplied
// scope references must belong to the acting organization. The four narrative
// fields are redacted before persistence.
func (s *Service) RecordMistake(ctx context.Context, actor events.Actor, meta events.Meta, in RecordMistakeInput) (MistakeRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return MistakeRecord{}, err
	}
	workspaceID, err := cleanOptionalToken("workspace_id", in.WorkspaceID, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	projectID, err := cleanOptionalToken("project_id", in.ProjectID, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	if !actor.AllowsScope(workspaceID, projectID, true) {
		return MistakeRecord{}, apperr.Forbidden("token scope does not permit recording mistakes in this scope")
	}
	taskID, err := cleanOptionalToken("task_id", in.TaskID, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	runID, err := cleanOptionalToken("run_id", in.RunID, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	scope, err := normalizeScope(in.Scope)
	if err != nil {
		return MistakeRecord{}, err
	}
	if err := validateScopeRequirement(scope, workspaceID, projectID); err != nil {
		return MistakeRecord{}, err
	}

	rootCause, _, err := redactAndCleanText("root_cause", in.RootCause, maxMistakeTextLength, true)
	if err != nil {
		return MistakeRecord{}, err
	}
	correction, _, err := redactAndCleanText("correction", in.Correction, maxMistakeTextLength, true)
	if err != nil {
		return MistakeRecord{}, err
	}
	recurrenceTrigger, _, err := redactAndCleanText("recurrence_trigger", in.RecurrenceTrigger, maxMistakeTextLength, true)
	if err != nil {
		return MistakeRecord{}, err
	}
	verification, _, err := redactAndCleanText("verification", in.Verification, maxMistakeTextLength, true)
	if err != nil {
		return MistakeRecord{}, err
	}

	var result MistakeRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}
		if taskID != "" {
			if err := validateTaskReferenceInTenant(ctx, tx, in.OrgID, projectID, taskID); err != nil {
				return err
			}
		}
		mistakeID, err := newID(id.PrefixMistake)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`CREATE mistake_record SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				task_id = IF $task_id = '' THEN NONE ELSE $task_id END,
				run_id = IF $run_id = '' THEN NONE ELSE $run_id END,
				reported_by_principal_id = $reported_by_principal_id,
				reported_by_kind = $reported_by_kind,
				root_cause = $root_cause,
				correction = $correction,
				recurrence_trigger = $recurrence_trigger,
				verification = $verification,
				status = 'open',
				scope = $scope RETURN AFTER;`,
			map[string]any{
				"id":                       mistakeID,
				"org_id":                   in.OrgID,
				"workspace_id":             workspaceID,
				"project_id":               projectID,
				"task_id":                  taskID,
				"run_id":                   runID,
				"reported_by_principal_id": actor.PrincipalID,
				"reported_by_kind":         actor.Kind,
				"root_cause":               rootCause,
				"correction":               correction,
				"recurrence_trigger":       recurrenceTrigger,
				"verification":             verification,
				"scope":                    scope,
			})
		if err != nil {
			return fmt.Errorf("learning: create mistake record: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("learning: mistake record %s not found after create", mistakeID)
		}
		record := decodeMistake(store.NormalizeRow(rows[0]))

		auditMeta := map[string]any{
			"organization_id":           in.OrgID,
			"workspace_id":              workspaceID,
			"project_id":                projectID,
			"mistake_id":                record.ID,
			"scope":                     scope,
			"status":                    record.Status,
			"task_id":                   taskID,
			"run_id":                    runID,
			"reported_by_principal_id":  actor.PrincipalID,
			"reported_by_kind":          actor.Kind,
			"root_cause_length":         len(rootCause),
			"correction_length":         len(correction),
			"recurrence_trigger_length": len(recurrenceTrigger),
			"verification_length":       len(verification),
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "mistake.record",
			ResourceType:     "mistake_record",
			ResourceID:       record.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "mistake.recorded",
				EntityType: "mistake_record",
				EntityID:   record.ID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = record
		return nil
	})
	if err != nil {
		return MistakeRecord{}, err
	}
	return result, nil
}

// ListMistakesPage returns one newest-first page of mistake records for orgID
// (optionally filtered by projectID and status) and enforces token scope ACLs.
func (s *Service) ListMistakesPage(ctx context.Context, actor events.Actor, orgID, projectID, status string, limit, offset int) ([]MistakeRecord, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	cleanProjectID, err := cleanOptionalToken("project_id", projectID, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	cleanStatus, err := cleanOptionalToken("status", status, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	if cleanStatus != "" {
		if _, ok := validMistakeStatuses[cleanStatus]; !ok {
			return nil, false, apperr.Invalid("status must be one of open, resolved, verified, retired")
		}
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, false, err
	}
	wsID, err := validateTenantScopeWorkspace(ctx, st, orgID, "", cleanProjectID)
	if err != nil {
		return nil, false, err
	}
	if !actor.AllowsScope(wsID, cleanProjectID, false) {
		return nil, false, apperr.Forbidden("token scope does not permit reading mistakes in this scope")
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	query := `SELECT ` + mistakeProjection + ` FROM mistake_record WHERE org_id = $org_id`
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if cleanProjectID != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = cleanProjectID
	}
	if cleanStatus != "" {
		query += ` AND status = $status`
		vars["status"] = cleanStatus
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("learning: list mistakes: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]MistakeRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeMistake(store.NormalizeRow(row)))
	}
	return out, hasMore, nil
}

// UpdateMistakeStatus applies an explicit lifecycle transition. Allowed
// transitions: open -> resolved|retired; resolved -> verified|retired|open;
// verified -> retired; retired is terminal. Any transition to the current
// status is idempotent: the existing record is returned unchanged without a
// new mutation, audit event, or outbox event. Unknown statuses are invalid,
// while disallowed transitions (including any transition out of retired to a
// different status) return apperr.Conflict.
func (s *Service) UpdateMistakeStatus(ctx context.Context, actor events.Actor, meta events.Meta, in UpdateMistakeStatusInput) (MistakeRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return MistakeRecord{}, err
	}
	mistakeID, err := cleanRequiredToken("mistake_id", in.MistakeID, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	newStatus, err := cleanRequiredToken("status", in.Status, maxTokenLength)
	if err != nil {
		return MistakeRecord{}, err
	}
	if _, ok := validMistakeStatuses[newStatus]; !ok {
		return MistakeRecord{}, apperr.Invalid("status must be one of open, resolved, verified, retired")
	}

	var result MistakeRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		if err := validateOrgExists(ctx, tx, in.OrgID); err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+mistakeProjection+` FROM mistake_record
				WHERE id = type::record('mistake_record', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": mistakeID, "org_id": in.OrgID})
		if err != nil {
			return fmt.Errorf("learning: read mistake record: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("mistake not found")
		}
		existing := decodeMistake(rows[0])
		workspaceID := ptrValue(existing.WorkspaceID)
		projectID := ptrValue(existing.ProjectID)
		if !actor.AllowsScope(workspaceID, projectID, true) {
			return apperr.Forbidden("token scope does not permit updating this mistake")
		}
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}
		if existing.Status == newStatus {
			result = existing
			return nil
		}
		allowed, known := allowedMistakeTransitions[existing.Status]
		if !known {
			return apperr.Conflict(fmt.Sprintf("mistake status %q cannot be transitioned", existing.Status))
		}
		if _, ok := allowed[newStatus]; !ok {
			return apperr.Conflict(fmt.Sprintf("mistake status transition from %s to %s is not allowed", existing.Status, newStatus))
		}

		updatedRows, err := queryRowsTx(ctx, tx,
			`UPDATE mistake_record SET status = $status, updated_at = time::now()
				WHERE id = type::record('mistake_record', $id) AND org_id = $org_id RETURN AFTER;`,
			map[string]any{"id": mistakeID, "org_id": in.OrgID, "status": newStatus})
		if err != nil {
			return fmt.Errorf("learning: update mistake status: %w", err)
		}
		if len(updatedRows) != 1 {
			return fmt.Errorf("learning: mistake record %s not found after status update", mistakeID)
		}
		updated := decodeMistake(store.NormalizeRow(updatedRows[0]))

		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    workspaceID,
			"project_id":      projectID,
			"mistake_id":      updated.ID,
			"scope":           updated.Scope,
			"previous_status": existing.Status,
			"from_status":     existing.Status,
			"status":          updated.Status,
			"to_status":       updated.Status,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "mistake.status",
			ResourceType:     "mistake_record",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "mistake.status_changed",
				EntityType: "mistake_record",
				EntityID:   updated.ID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return MistakeRecord{}, err
	}
	return result, nil
}
