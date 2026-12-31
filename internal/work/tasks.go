package work

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
)

// CreateTask creates a task in the project's current workflow version at the
// workflow initial state. The initial state transition is not recorded as a
// task_transition row; task_transition only stores actual state changes. When
// the project has no workflow, the default workflow is seeded first. A nonblank
// parent task must exist in the same project and a nonblank assignee principal
// must exist in the same organization.
func (s *Service) CreateTask(ctx context.Context, actor events.Actor, meta events.Meta, in CreateTaskInput) (Task, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return Task{}, err
	}
	redactedTitle, _ := redact.String(in.Title)
	title, err := cleanRequired("title", redactedTitle, maxTitleLength)
	if err != nil {
		return Task{}, err
	}
	redactedDescription, _ := redact.String(in.Description)
	description, err := cleanOptionalMultiline("description", redactedDescription, maxDescriptionLength)
	if err != nil {
		return Task{}, err
	}
	parentTaskID, err := cleanOptional("parent_task_id", in.ParentTaskID, 200)
	if err != nil {
		return Task{}, err
	}
	assigneeID, err := cleanOptional("assignee_principal_id", in.AssigneePrincipalID, 200)
	if err != nil {
		return Task{}, err
	}
	hasDue := in.DueAt != nil
	var dueAt time.Time
	if hasDue {
		dueAt = in.DueAt.UTC()
	}
	if _, err := s.EnsureDefaultWorkflow(ctx, actor, meta, in.OrgID, in.WorkspaceID, in.ProjectID); err != nil {
		return Task{}, err
	}

	var result Task
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}

		wfRows, err := queryRowsTx(ctx, tx,
			`SELECT `+workflowProjection+` FROM workflow
				WHERE org_id = $org_id AND project_id = $project_id LIMIT 1;`,
			map[string]any{"org_id": in.OrgID, "project_id": in.ProjectID})
		if err != nil {
			return fmt.Errorf("work: read workflow: %w", err)
		}
		if len(wfRows) == 0 {
			return apperr.Invalid("project has no workflow; create workflow first")
		}
		workflow, err := decodeWorkflow(wfRows[0])
		if err != nil {
			return err
		}
		if _, ok := stateDefinition(workflow.Definition, workflow.Definition.InitialState); !ok {
			return fmt.Errorf("work: workflow %s initial state is not declared", workflow.ID)
		}

		if parentTaskID != "" {
			parentRows, err := queryRowsTx(ctx, tx,
				`SELECT record::id(id) AS id FROM task
					WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
				map[string]any{"task_id": parentTaskID, "org_id": in.OrgID, "project_id": in.ProjectID})
			if err != nil {
				return fmt.Errorf("work: read parent task: %w", err)
			}
			if len(parentRows) == 0 {
				return apperr.NotFound("parent task not found")
			}
		}
		if assigneeID != "" {
			assigneeRows, err := queryRowsTx(ctx, tx,
				`SELECT record::id(id) AS id FROM principal
					WHERE id = type::record('principal', $principal_id) AND org_id = $org_id LIMIT 1;`,
				map[string]any{"principal_id": assigneeID, "org_id": in.OrgID})
			if err != nil {
				return fmt.Errorf("work: read assignee principal: %w", err)
			}
			if len(assigneeRows) == 0 {
				return apperr.NotFound("assignee principal not found")
			}
		}

		if err := enforceWIPLimitTx(ctx, tx, in.OrgID, in.ProjectID, workflow.ID, workflow.Definition, workflow.Definition, workflow.Definition.InitialState); err != nil {
			return err
		}

		taskID, err := newID(id.PrefixTask)
		if err != nil {
			return err
		}
		nextPosition := 0
		positionRows, err := queryRowsTx(ctx, tx,
			`SELECT position FROM task
				WHERE org_id = $org_id AND project_id = $project_id
				ORDER BY position DESC LIMIT 1;`,
			map[string]any{"org_id": in.OrgID, "project_id": in.ProjectID})
		if err != nil {
			return fmt.Errorf("work: read task position: %w", err)
		}
		if len(positionRows) == 1 {
			if current, ok := intValue(positionRows[0]["position"]); ok {
				nextPosition = current + 1
			}
		}
		rows, err := queryRowsTx(ctx, tx,
			`CREATE task SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id, workflow_id = $workflow_id, workflow_version = $workflow_version,
				title = $title, description = IF $description = '' THEN NONE ELSE $description END,
				status = $status, priority = $priority, position = $position,
				parent_task_id = IF $parent_task_id = '' THEN NONE ELSE $parent_task_id END,
				assignee_principal_id = IF $assignee_principal_id = '' THEN NONE ELSE $assignee_principal_id END,
				due_at = IF $has_due THEN $due_at ELSE NONE END,
				attempts = 0, created_by = $created_by RETURN AFTER;`,
			map[string]any{
				"id":                    taskID,
				"org_id":                in.OrgID,
				"workspace_id":          resolvedWorkspace,
				"project_id":            in.ProjectID,
				"workflow_id":           workflow.ID,
				"workflow_version":      workflow.Version,
				"title":                 title,
				"description":           description,
				"status":                workflow.Definition.InitialState,
				"priority":              in.Priority,
				"position":              nextPosition,
				"parent_task_id":        parentTaskID,
				"assignee_principal_id": assigneeID,
				"has_due":               hasDue,
				"due_at":                dueAt,
				"created_by":            actor.PrincipalID,
			})
		if err != nil {
			return fmt.Errorf("work: create task: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("work: task %s not found after create", taskID)
		}
		task, err := decodeTask(normalizeTaskAfterRow(rows[0]))
		if err != nil {
			return err
		}

		auditMeta := map[string]any{
			"organization_id":  in.OrgID,
			"workspace_id":     resolvedWorkspace,
			"project_id":       in.ProjectID,
			"task_id":          taskID,
			"workflow_id":      workflow.ID,
			"workflow_version": workflow.Version,
			"status":           task.Status,
			"priority":         task.Priority,
		}
		outboxPayload := map[string]any{
			"organization_id":  in.OrgID,
			"workspace_id":     resolvedWorkspace,
			"project_id":       in.ProjectID,
			"task_id":          taskID,
			"workflow_id":      workflow.ID,
			"workflow_version": workflow.Version,
			"status":           task.Status,
			"priority":         task.Priority,
			"created_by":       actor.PrincipalID,
		}
		if parentTaskID != "" {
			auditMeta["parent_task_id"] = parentTaskID
			outboxPayload["parent_task_id"] = parentTaskID
		}
		if assigneeID != "" {
			auditMeta["assignee_principal_id"] = assigneeID
			outboxPayload["assignee_principal_id"] = assigneeID
		}
		if hasDue {
			auditMeta["due_at"] = dueAt.Format(time.RFC3339Nano)
			outboxPayload["due_at"] = dueAt.Format(time.RFC3339Nano)
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.create",
			ResourceType:     "task",
			ResourceID:       taskID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.create",
				EntityType: "task",
				EntityID:   taskID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = task
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return result, nil
}

// ReorderTasks updates the manual ordering position of one or more tasks in
// a project. Items are validated atomically and the update is audited.
func (s *Service) ReorderTasks(ctx context.Context, actor events.Actor, meta events.Meta, in ReorderTasksInput) error {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return err
	}
	if err := s.requireStore(); err != nil {
		return err
	}
	if len(in.Items) == 0 {
		return apperr.Invalid("items is required")
	}
	if len(in.Items) > 1000 {
		return apperr.Invalid("items must contain at most 1000 entries")
	}
	seen := make(map[string]bool, len(in.Items))
	items := make([]TaskPosition, 0, len(in.Items))
	for _, item := range in.Items {
		taskID := strings.TrimSpace(item.TaskID)
		if taskID == "" {
			return apperr.Invalid("task_id is required")
		}
		if seen[taskID] {
			return apperr.Invalid(fmt.Sprintf("duplicate task_id %q", taskID))
		}
		if item.Position < 0 || item.Position > 1000000000 {
			return apperr.Invalid("position is out of range")
		}
		seen[taskID] = true
		items = append(items, TaskPosition{TaskID: taskID, Position: item.Position})
	}
	if err := s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		taskIDs := make([]string, 0, len(items))
		for _, item := range items {
			taskIDs = append(taskIDs, item.TaskID)
			rows, err := queryRowsTx(ctx, tx,
				`UPDATE task SET position = $position, updated_at = time::now()
					WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
					RETURN AFTER;`,
				map[string]any{
					"task_id":    item.TaskID,
					"org_id":     in.OrgID,
					"project_id": in.ProjectID,
					"position":   item.Position,
				})
			if err != nil {
				return fmt.Errorf("work: update task position: %w", err)
			}
			if len(rows) != 1 {
				return apperr.NotFound("task not found")
			}
		}
		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      in.ProjectID,
			"task_count":      len(items),
			"task_ids":        taskIDs,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.reorder",
			ResourceType:     "project",
			ResourceID:       in.ProjectID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.reorder",
				EntityType: "project",
				EntityID:   in.ProjectID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// GetTask returns one task scoped to the organization and project.
func (s *Service) GetTask(ctx context.Context, actor events.Actor, orgID, projectID, taskID string) (Task, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Task{}, err
	}
	if err := s.requireStore(); err != nil {
		return Task{}, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return Task{}, err
	}
	if strings.TrimSpace(taskID) == "" {
		return Task{}, apperr.Invalid("task_id is required")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+taskProjection+` FROM task
			WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"task_id": taskID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return Task{}, fmt.Errorf("work: read task: %w", err)
	}
	if len(rows) == 0 {
		return Task{}, apperr.NotFound("task not found")
	}
	return decodeTask(rows[0])
}

// ListTasks returns tasks in the project ordered by created_at ASC then id
// ASC. Nonblank filter fields are applied in the database query. The returned
// slice is always non-nil.
func (s *Service) ListTasks(ctx context.Context, actor events.Actor, orgID, projectID string, filter TaskFilter) ([]Task, error) {
	items, _, err := s.ListTasksPage(ctx, actor, orgID, projectID, filter, 0)
	return items, err
}

// ListTasksPage returns one ordered page of tasks and reports whether more
// tasks exist after this page.
func (s *Service) ListTasksPage(ctx context.Context, actor events.Actor, orgID, projectID string, filter TaskFilter, offset int) ([]Task, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	if err := s.requireStore(); err != nil {
		return nil, false, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, false, err
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	query := `SELECT ` + taskProjection + ` FROM task WHERE org_id = $org_id AND project_id = $project_id`
	vars := map[string]any{"org_id": orgID, "project_id": projectID}
	if status := strings.TrimSpace(filter.Status); status != "" {
		query += ` AND status = $status`
		vars["status"] = status
	}
	if assignee := strings.TrimSpace(filter.AssigneePrincipalID); assignee != "" {
		query += ` AND assignee_principal_id = $assignee_principal_id`
		vars["assignee_principal_id"] = assignee
	}
	if parent := strings.TrimSpace(filter.ParentTaskID); parent != "" {
		query += ` AND parent_task_id = $parent_task_id`
		vars["parent_task_id"] = parent
	}
	limit := normalizeListLimit(filter.Limit)
	query += ` ORDER BY position ASC, created_at ASC, id ASC LIMIT $limit START $offset;`
	vars["limit"] = limit + 1
	vars["offset"] = offset
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("work: list tasks: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]Task, 0, len(rows))
	for _, row := range rows {
		task, err := decodeTask(row)
		if err != nil {
			return nil, false, err
		}
		out = append(out, task)
	}
	return out, hasMore, nil
}

func selectTaskTx(ctx context.Context, tx *store.Tx, orgID, projectID, taskID string) (Task, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+taskProjection+` FROM task
			WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"task_id": taskID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return Task{}, false, fmt.Errorf("work: read task: %w", err)
	}
	if len(rows) == 0 {
		return Task{}, false, apperr.NotFound("task not found")
	}
	return decodeTaskState(rows[0])
}

// ClaimTask acquires a lease for the acting principal. A specified TaskID
// must belong to the project. With an empty TaskID the service claims the
// highest-priority, oldest claimable non-terminal task in the project.
// Claimable means the task is not in a terminal state (initial state, or a
// state with an outgoing transition) and has no active lease; an expired lease
// may be reclaimed, overwriting the old lease and incrementing attempts.
// Every successful claim generates a new lease ID and increments attempts.
// LeaseTTL must be positive and at most 24h.
func (s *Service) ClaimTask(ctx context.Context, actor events.Actor, meta events.Meta, in ClaimInput) (Task, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return Task{}, err
	}
	if err := validateLeaseTTL(in.LeaseTTL); err != nil {
		return Task{}, err
	}
	taskID := strings.TrimSpace(in.TaskID)

	var result Task
	// Auto-claim batches contend on the project's task rows plus the audit and
	// outbox chain heads, so claims use a larger bounded retry budget than
	// single-row mutations.
	err := s.withTxAttempts(ctx, in.OrgID, maxClaimTxAttempts, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		if _, err := resolveWorkspace(project, in.WorkspaceID); err != nil {
			return err
		}
		leaseID, err := newID(prefixLease)
		if err != nil {
			return err
		}
		expiresAt := time.Now().UTC().Add(in.LeaseTTL)

		var task Task
		if taskID != "" {
			selected, leaseActive, err := selectTaskTx(ctx, tx, in.OrgID, in.ProjectID, taskID)
			if err != nil {
				return err
			}
			def, err := loadWorkflowDefinitionTx(ctx, tx, in.OrgID, in.ProjectID, selected.WorkflowID, selected.WorkflowVersion)
			if err != nil {
				return err
			}
			if isTerminalState(def, selected.Status) {
				return apperr.Conflict("task is in a terminal state and cannot be claimed")
			}
			if leaseActive {
				return apperr.Conflict("task is already claimed")
			}
			task = selected
		} else {
			defs := make(map[string]WorkflowDefinition)
			found := false
			for offset := 0; !found; offset += autoClaimPageSize {
				rows, err := queryRowsTx(ctx, tx,
					`SELECT `+taskProjection+` FROM task
						WHERE org_id = $org_id AND project_id = $project_id
							AND (lease_id = NONE OR lease_expires_at = NONE OR lease_expires_at <= time::now())
						ORDER BY priority DESC, created_at ASC, id ASC
						LIMIT $limit START $offset;`,
					map[string]any{
						"org_id":     in.OrgID,
						"project_id": in.ProjectID,
						"limit":      autoClaimPageSize,
						"offset":     offset,
					})
				if err != nil {
					return fmt.Errorf("work: list claimable tasks: %w", err)
				}
				for _, row := range rows {
					candidate, active, err := decodeTaskState(row)
					if err != nil {
						return err
					}
					if active {
						continue
					}
					key := fmt.Sprintf("%s:%d", candidate.WorkflowID, candidate.WorkflowVersion)
					def, ok := defs[key]
					if !ok {
						def, err = loadWorkflowDefinitionTx(ctx, tx, in.OrgID, in.ProjectID, candidate.WorkflowID, candidate.WorkflowVersion)
						if err != nil {
							return err
						}
						defs[key] = def
					}
					if isTerminalState(def, candidate.Status) {
						continue
					}
					task = candidate
					found = true
					break
				}
				if len(rows) < autoClaimPageSize {
					break
				}
			}
			if !found {
				return apperr.Conflict("no claimable task available")
			}
		}

		newAttempts := task.Attempts + 1
		updatedRows, err := queryRowsTx(ctx, tx,
			`UPDATE task SET lease_id = $lease_id, lease_owner_principal_id = $lease_owner,
				lease_expires_at = $lease_expires_at, attempts = $attempts, updated_at = time::now()
				WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
					AND (lease_id = NONE OR lease_expires_at = NONE OR lease_expires_at <= time::now()) RETURN AFTER;`,
			map[string]any{
				"task_id":          task.ID,
				"org_id":           in.OrgID,
				"project_id":       in.ProjectID,
				"lease_id":         leaseID,
				"lease_owner":      actor.PrincipalID,
				"lease_expires_at": expiresAt,
				"attempts":         newAttempts,
			})
		if err != nil {
			return fmt.Errorf("work: claim task: %w", err)
		}
		if len(updatedRows) != 1 {
			return fmt.Errorf("work: task %s claim raced with another writer: %w", task.ID, errRetryTx)
		}
		updated, _, err := decodeTaskState(normalizeTaskAfterRow(updatedRows[0]))
		if err != nil {
			return err
		}
		if updated.LeaseID == nil || *updated.LeaseID != leaseID ||
			updated.LeaseOwner == nil || *updated.LeaseOwner != actor.PrincipalID || updated.Attempts != newAttempts {
			return fmt.Errorf("work: claim task %s raced with another writer: %w", task.ID, errRetryTx)
		}

		expiresText := expiresAt.Format(time.RFC3339Nano)
		auditMeta := map[string]any{
			"organization_id":          in.OrgID,
			"workspace_id":             updated.WorkspaceID,
			"project_id":               in.ProjectID,
			"task_id":                  updated.ID,
			"workflow_id":              updated.WorkflowID,
			"workflow_version":         updated.WorkflowVersion,
			"status":                   updated.Status,
			"priority":                 updated.Priority,
			"lease_id":                 leaseID,
			"lease_owner_principal_id": actor.PrincipalID,
			"lease_expires_at":         expiresText,
			"attempts":                 updated.Attempts,
		}
		outboxPayload := map[string]any{
			"organization_id":          in.OrgID,
			"workspace_id":             updated.WorkspaceID,
			"project_id":               in.ProjectID,
			"task_id":                  updated.ID,
			"lease_id":                 leaseID,
			"lease_owner_principal_id": actor.PrincipalID,
			"lease_expires_at":         expiresText,
			"attempts":                 updated.Attempts,
			"status":                   updated.Status,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      updated.WorkspaceID,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.claim",
			ResourceType:     "task",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.claim",
				EntityType: "task",
				EntityID:   updated.ID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = updated
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return result, nil
}

// RenewLease extends an active lease owned by the acting principal. The
// presented leaseID must match the task's current lease and owner and the
// lease must not be expired; otherwise RenewLease returns apperr.Conflict with
// "lease lost". TTL must be positive and at most 24h.
func (s *Service) RenewLease(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, taskID, leaseID string, ttl time.Duration) (Task, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Task{}, err
	}
	if err := validateLeaseTTL(ttl); err != nil {
		return Task{}, err
	}
	if strings.TrimSpace(taskID) == "" {
		return Task{}, apperr.Invalid("task_id is required")
	}
	leaseID = strings.TrimSpace(leaseID)

	var result Task
	err := s.withTx(ctx, orgID, func(tx *store.Tx) error {
		if _, err := loadProjectTx(ctx, tx, orgID, projectID); err != nil {
			return err
		}
		task, leaseActive, err := selectTaskTx(ctx, tx, orgID, projectID, taskID)
		if err != nil {
			return err
		}
		if !leaseActive || leaseID == "" || task.LeaseID == nil || *task.LeaseID != leaseID ||
			task.LeaseOwner == nil || *task.LeaseOwner != actor.PrincipalID {
			return apperr.Conflict("lease lost")
		}
		newExpires := time.Now().UTC().Add(ttl)
		rows, err := queryRowsTx(ctx, tx,
			`UPDATE task SET lease_expires_at = $lease_expires_at, updated_at = time::now()
				WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
					AND lease_id = $lease_id AND lease_owner_principal_id = $lease_owner
					AND lease_expires_at != NONE AND lease_expires_at > time::now() RETURN AFTER;`,
			map[string]any{
				"task_id":          taskID,
				"org_id":           orgID,
				"project_id":       projectID,
				"lease_id":         leaseID,
				"lease_owner":      actor.PrincipalID,
				"lease_expires_at": newExpires,
			})
		if err != nil {
			return fmt.Errorf("work: renew lease: %w", err)
		}
		if len(rows) != 1 {
			return apperr.Conflict("lease lost")
		}
		updated, updatedActive, err := decodeTaskState(normalizeTaskAfterRow(rows[0]))
		if err != nil {
			return err
		}
		if !updatedActive || updated.LeaseID == nil || *updated.LeaseID != leaseID || updated.LeaseOwner == nil || *updated.LeaseOwner != actor.PrincipalID {
			return apperr.Conflict("lease lost")
		}

		expiresText := newExpires.Format(time.RFC3339Nano)
		auditMeta := map[string]any{
			"organization_id":          orgID,
			"workspace_id":             updated.WorkspaceID,
			"project_id":               projectID,
			"task_id":                  taskID,
			"lease_id":                 leaseID,
			"lease_owner_principal_id": actor.PrincipalID,
			"lease_expires_at":         expiresText,
			"ttl_seconds":              int(ttl / time.Second),
		}
		outboxPayload := map[string]any{
			"organization_id":          orgID,
			"workspace_id":             updated.WorkspaceID,
			"project_id":               projectID,
			"task_id":                  taskID,
			"lease_id":                 leaseID,
			"lease_owner_principal_id": actor.PrincipalID,
			"lease_expires_at":         expiresText,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      updated.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.lease.renew",
			ResourceType:     "task",
			ResourceID:       taskID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.lease.renew",
				EntityType: "task",
				EntityID:   taskID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = updated
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return result, nil
}

// TransitionTask moves a task along an allowed transition of the immutable
// workflow_version snapshot referenced by the task. Destination WIP limits are
// enforced across all tasks currently in the destination status in the project
// and serialized through the workflow row so concurrent transitions cannot
// exceed the limit.
//
// Lease fencing rules:
//   - If the task has an active, non-expired lease, leaseID must equal the
//     current lease and the acting principal must be its owner; otherwise
//     apperr.Conflict("lease lost") is returned. A successful transition while
//     holding an active lease keeps that lease active for subsequent fenced
//     mutations, except when entering a terminal state, where the lease is
//     released (cleared) along with the status change.
//   - If the presented leaseID is nonblank when the task has no active lease
//     (no lease or an expired lease), the transition is rejected with
//     apperr.Conflict("lease lost"); a stale lease never mutates a task.
//   - Without an active lease, a transition with an empty leaseID is allowed
//     (no lease, or an expired lease treated as lost) and clears any expired
//     lease fields on the task.
//
// A task_transition row and task.transition audit/outbox events are written in
// the same transaction as the status update.
func (s *Service) TransitionTask(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, taskID, toStatus, leaseID, rationale string) (Task, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Task{}, err
	}
	cleanToStatus, err := cleanRequired("to_status", toStatus, maxStateNameLength)
	if err != nil {
		return Task{}, err
	}
	redactedRationale, _ := redact.String(rationale)
	cleanRationale, err := cleanOptional("rationale", redactedRationale, maxRationaleLength)
	if err != nil {
		return Task{}, err
	}
	if strings.TrimSpace(taskID) == "" {
		return Task{}, apperr.Invalid("task_id is required")
	}
	leaseID = strings.TrimSpace(leaseID)

	var result Task
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		task, leaseActive, err := selectTaskTx(ctx, tx, orgID, projectID, taskID)
		if err != nil {
			return err
		}
		def, err := loadWorkflowDefinitionTx(ctx, tx, orgID, projectID, task.WorkflowID, task.WorkflowVersion)
		if err != nil {
			return err
		}
		currentDef, err := loadCurrentWorkflowDefinitionTx(ctx, tx, orgID, projectID, task.WorkflowID)
		if err != nil {
			return err
		}
		if !transitionAllowed(def, task.Status, cleanToStatus) {
			return apperr.Conflict(fmt.Sprintf("transition from %q to %q is not allowed", task.Status, cleanToStatus))
		}

		clearLease := false
		recordedLeaseID := ""
		if leaseActive {
			if leaseID == "" || task.LeaseID == nil || *task.LeaseID != leaseID ||
				task.LeaseOwner == nil || *task.LeaseOwner != actor.PrincipalID {
				return apperr.Conflict("lease lost")
			}
			recordedLeaseID = leaseID
		} else {
			if leaseID != "" {
				return apperr.Conflict("lease lost")
			}
			clearLease = true
		}

		if _, ok := stateDefinition(def, cleanToStatus); !ok {
			return fmt.Errorf("work: destination state %q not found in workflow definition", cleanToStatus)
		}
		if err := enforceWIPLimitTx(ctx, tx, orgID, projectID, task.WorkflowID, currentDef, def, cleanToStatus); err != nil {
			return err
		}

		clearTaskLease := clearLease || isTerminalState(def, cleanToStatus)
		updateSQL := `UPDATE task SET status = $to_status, updated_at = time::now()`
		if clearTaskLease {
			updateSQL += `, lease_id = NONE, lease_owner_principal_id = NONE, lease_expires_at = NONE`
		}
		updateSQL += ` WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id AND status = $from_status`
		updateVars := map[string]any{
			"task_id":     taskID,
			"org_id":      orgID,
			"project_id":  projectID,
			"from_status": task.Status,
			"to_status":   cleanToStatus,
		}
		if leaseActive {
			updateSQL += ` AND lease_id = $lease_id AND lease_owner_principal_id = $lease_owner
				AND lease_expires_at != NONE AND lease_expires_at > time::now()`
			updateVars["lease_id"] = leaseID
			updateVars["lease_owner"] = actor.PrincipalID
		} else {
			updateSQL += ` AND (lease_id = NONE OR lease_expires_at = NONE OR lease_expires_at <= time::now())`
		}
		updateSQL += ` RETURN AFTER;`
		rows, err := queryRowsTx(ctx, tx, updateSQL, updateVars)
		if err != nil {
			return fmt.Errorf("work: transition task: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("work: task %s transition raced with another writer: %w", taskID, errRetryTx)
		}
		updated, updatedLeaseActive, err := decodeTaskState(normalizeTaskAfterRow(rows[0]))
		if err != nil {
			return err
		}
		if updated.Status != cleanToStatus {
			return fmt.Errorf("work: task %s transition raced with another writer: %w", taskID, errRetryTx)
		}
		if clearTaskLease {
			if updated.LeaseID != nil || updated.LeaseOwner != nil || updated.LeaseExpiresAt != nil {
				return fmt.Errorf("work: task %s transition lease clear raced with another writer: %w", taskID, errRetryTx)
			}
		} else if !updatedLeaseActive || updated.LeaseID == nil || *updated.LeaseID != leaseID ||
			updated.LeaseOwner == nil || *updated.LeaseOwner != actor.PrincipalID {
			return fmt.Errorf("work: task %s transition lease fencing raced with another writer: %w", taskID, errRetryTx)
		}

		transitionID, err := newID(prefixTaskTransition)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE task_transition SET id = $id, org_id = $org_id, project_id = $project_id,
				task_id = $task_id, from_status = $from_status, to_status = $to_status,
				actor_principal_id = $actor_principal_id,
				lease_id = IF $lease_id = '' THEN NONE ELSE $lease_id END,
				rationale = IF $rationale = '' THEN NONE ELSE $rationale END;`,
			map[string]any{
				"id":                 transitionID,
				"org_id":             orgID,
				"project_id":         projectID,
				"task_id":            taskID,
				"from_status":        task.Status,
				"to_status":          cleanToStatus,
				"actor_principal_id": actor.PrincipalID,
				"lease_id":           recordedLeaseID,
				"rationale":          cleanRationale,
			}); err != nil {
			return fmt.Errorf("work: insert task transition: %w", err)
		}

		auditMeta := map[string]any{
			"organization_id":  orgID,
			"workspace_id":     project.WorkspaceID,
			"project_id":       projectID,
			"task_id":          taskID,
			"workflow_id":      task.WorkflowID,
			"workflow_version": task.WorkflowVersion,
			"from_status":      task.Status,
			"to_status":        cleanToStatus,
			"rationale":        cleanRationale,
			"transition_id":    transitionID,
		}
		outboxPayload := map[string]any{
			"organization_id":  orgID,
			"workspace_id":     project.WorkspaceID,
			"project_id":       projectID,
			"task_id":          taskID,
			"workflow_id":      task.WorkflowID,
			"workflow_version": task.WorkflowVersion,
			"from_status":      task.Status,
			"to_status":        cleanToStatus,
			"rationale":        cleanRationale,
		}
		if recordedLeaseID != "" {
			auditMeta["lease_id"] = recordedLeaseID
			outboxPayload["lease_id"] = recordedLeaseID
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      project.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.transition",
			ResourceType:     "task",
			ResourceID:       taskID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.transition",
				EntityType: "task",
				EntityID:   taskID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = updated
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return result, nil
}
