package work

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
)

const (
	maxTags             = 50
	maxTagLength        = 50
	maxCommentLength    = 5000
	maxSprintPoints     = 1000000
	maxTimeEstimateSecs = 10 * 365 * 24 * 60 * 60
)

// UpdateTask applies a partial update to the mutable detail fields of a task.
// It follows the same transaction, audit and outbox guarantees as the other
// work mutations and returns the updated task projection.
func (s *Service) UpdateTask(ctx context.Context, actor events.Actor, meta events.Meta, in UpdateTaskInput) (Task, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return Task{}, err
	}
	if err := s.requireStore(); err != nil {
		return Task{}, err
	}
	taskID := strings.TrimSpace(in.TaskID)
	if taskID == "" {
		return Task{}, apperr.Invalid("task_id is required")
	}

	var result Task
	err := s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		existing, _, err := selectTaskTx(ctx, tx, in.OrgID, in.ProjectID, taskID)
		if err != nil {
			return err
		}

		title := existing.Title
		description := existing.Description
		priority := existing.Priority
		assigneeID := existing.AssigneePrincipalID
		dueAt := existing.DueAt
		startDate := existing.StartDate
		timeEstimate := existing.TimeEstimateSeconds
		sprintPoints := existing.SprintPoints
		tags := append([]string(nil), existing.Tags...)
		if tags == nil {
			tags = []string{}
		}
		changes := make([]string, 0, 10)

		if in.Title != nil {
			redactedTitle, _ := redact.String(*in.Title)
			cleanTitle, err := cleanRequired("title", redactedTitle, maxTitleLength)
			if err != nil {
				return err
			}
			if cleanTitle != title {
				title = cleanTitle
				changes = append(changes, "title")
			}
		}
		if in.Description != nil {
			redactedDescription, _ := redact.String(*in.Description)
			cleanDescription, err := cleanOptionalMultiline("description", redactedDescription, maxDescriptionLength)
			if err != nil {
				return err
			}
			var next *string
			if cleanDescription != "" {
				next = &cleanDescription
			}
			if !optionalStringEqual(description, next) {
				description = next
				changes = append(changes, "description")
			}
		}
		if in.Priority != nil {
			if *in.Priority != priority {
				priority = *in.Priority
				changes = append(changes, "priority")
			}
		}
		if in.AssigneePrincipalID != nil {
			cleanAssignee, err := cleanOptional("assignee_principal_id", strings.TrimSpace(*in.AssigneePrincipalID), 200)
			if err != nil {
				return err
			}
			var next *string
			if cleanAssignee != "" {
				rows, err := queryRowsTx(ctx, tx,
					`SELECT record::id(id) AS id FROM principal
						WHERE id = type::record('principal', $principal_id) AND org_id = $org_id LIMIT 1;`,
					map[string]any{"principal_id": cleanAssignee, "org_id": in.OrgID})
				if err != nil {
					return fmt.Errorf("work: read assignee principal: %w", err)
				}
				if len(rows) == 0 {
					return apperr.NotFound("assignee principal not found")
				}
				next = &cleanAssignee
			}
			if !optionalStringEqual(assigneeID, next) {
				assigneeID = next
				changes = append(changes, "assignee_principal_id")
			}
		}
		if in.DueAt != nil {
			parsed, err := parseOptionalTaskTime("due_at", *in.DueAt)
			if err != nil {
				return err
			}
			next := formatOptionalTaskTime(parsed)
			if !optionalStringEqual(dueAt, next) {
				dueAt = next
				changes = append(changes, "due_at")
			}
		}
		if in.StartDate != nil {
			parsed, err := parseOptionalTaskTime("start_date", *in.StartDate)
			if err != nil {
				return err
			}
			next := formatOptionalTaskTime(parsed)
			if !optionalStringEqual(startDate, next) {
				startDate = next
				changes = append(changes, "start_date")
			}
		}
		if in.TimeEstimateSeconds != nil {
			if *in.TimeEstimateSeconds < 0 || *in.TimeEstimateSeconds > maxTimeEstimateSecs {
				return apperr.Invalid("time_estimate_seconds is out of range")
			}
			if *in.TimeEstimateSeconds != timeEstimate {
				timeEstimate = *in.TimeEstimateSeconds
				changes = append(changes, "time_estimate_seconds")
			}
		}
		if in.SprintPoints != nil {
			if *in.SprintPoints < 0 || *in.SprintPoints > maxSprintPoints {
				return apperr.Invalid("sprint_points is out of range")
			}
			if *in.SprintPoints != sprintPoints {
				sprintPoints = *in.SprintPoints
				changes = append(changes, "sprint_points")
			}
		}
		if in.Tags != nil {
			normalized, err := normalizeTaskTags(*in.Tags)
			if err != nil {
				return err
			}
			if !stringSlicesEqual(tags, normalized) {
				tags = normalized
				changes = append(changes, "tags")
			}
			if err := ensureDefaultTaskTagsTx(ctx, tx, in.OrgID, resolvedWorkspace, in.ProjectID); err != nil {
				return err
			}
			for _, tagName := range tags {
				if err := ensureTaskTagByNameTx(ctx, tx, in.OrgID, resolvedWorkspace, in.ProjectID, tagName); err != nil {
					return err
				}
			}
		}

		if len(changes) == 0 {
			result = existing
			return nil
		}

		descriptionArg := ""
		hasDescription := description != nil
		if hasDescription {
			descriptionArg = *description
		}
		assigneeArg := ""
		hasAssignee := assigneeID != nil
		if hasAssignee {
			assigneeArg = *assigneeID
		}
		var dueArg any
		hasDue := dueAt != nil
		if hasDue {
			parsed, err := time.Parse(time.RFC3339Nano, *dueAt)
			if err != nil {
				return fmt.Errorf("work: parse stored due_at: %w", err)
			}
			dueArg = parsed.UTC()
		}
		var startArg any
		hasStart := startDate != nil
		if hasStart {
			parsed, err := time.Parse(time.RFC3339Nano, *startDate)
			if err != nil {
				return fmt.Errorf("work: parse stored start_date: %w", err)
			}
			startArg = parsed.UTC()
		}
		tagsJSON := ""
		if len(tags) > 0 {
			raw, err := json.Marshal(tags)
			if err != nil {
				return fmt.Errorf("work: encode tags_json: %w", err)
			}
			tagsJSON = string(raw)
		}

		rows, err := queryRowsTx(ctx, tx,
			`UPDATE task SET
				title = $title,
				description = IF $has_description THEN $description ELSE NONE END,
				priority = $priority,
				assignee_principal_id = IF $has_assignee THEN $assignee_principal_id ELSE NONE END,
				due_at = IF $has_due THEN $due_at ELSE NONE END,
				start_date = IF $has_start THEN $start_date ELSE NONE END,
				time_estimate_seconds = $time_estimate_seconds,
				sprint_points = $sprint_points,
				tags_json = IF $tags_json = '' THEN NONE ELSE $tags_json END,
				updated_at = time::now()
			 WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
			 RETURN AFTER;`,
			map[string]any{
				"task_id":               taskID,
				"org_id":                in.OrgID,
				"project_id":            in.ProjectID,
				"title":                 title,
				"has_description":       hasDescription,
				"description":           descriptionArg,
				"priority":              priority,
				"has_assignee":          hasAssignee,
				"assignee_principal_id": assigneeArg,
				"has_due":               hasDue,
				"due_at":                dueArg,
				"has_start":             hasStart,
				"start_date":            startArg,
				"time_estimate_seconds": timeEstimate,
				"sprint_points":         sprintPoints,
				"tags_json":             tagsJSON,
			})
		if err != nil {
			return fmt.Errorf("work: update task: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("work: task %s update raced with another writer: %w", taskID, errRetryTx)
		}
		updated, err := decodeTask(normalizeTaskAfterRow(rows[0]))
		if err != nil {
			return err
		}

		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      in.ProjectID,
			"task_id":         taskID,
			"changed_fields":  changes,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.update",
			ResourceType:     "task",
			ResourceID:       taskID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.update",
				EntityType: "task",
				EntityID:   taskID,
				Payload:    auditMeta,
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

func optionalStringEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func formatOptionalTaskTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	formatted := t.UTC().Format(time.RFC3339Nano)
	return &formatted
}

func parseOptionalTaskTime(field, raw string) (*time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil, apperr.Invalid(fmt.Sprintf("%s must be an RFC3339 timestamp", field))
	}
	utc := parsed.UTC()
	return &utc, nil
}

func normalizeTaskTags(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		clean, err := cleanOptional("tags", item, maxTagLength)
		if err != nil {
			return nil, err
		}
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) > maxTags {
			return nil, apperr.Invalid(fmt.Sprintf("tags must contain at most %d entries", maxTags))
		}
	}
	return out, nil
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// AddTaskComment creates a comment on a task.
func (s *Service) AddTaskComment(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID, taskID, body string) (TaskComment, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return TaskComment{}, err
	}
	if err := s.requireStore(); err != nil {
		return TaskComment{}, err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return TaskComment{}, apperr.Invalid("task_id is required")
	}
	redactedBody, _ := redact.String(body)
	cleanBody, err := cleanOptionalMultiline("body", redactedBody, maxCommentLength)
	if err != nil {
		return TaskComment{}, err
	}
	if cleanBody == "" {
		return TaskComment{}, apperr.Invalid("body is required")
	}

	var result TaskComment
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, workspaceID)
		if err != nil {
			return err
		}
		if err := validateTaskReferenceTx(ctx, tx, orgID, projectID, taskID, "task not found"); err != nil {
			return err
		}
		commentID, err := id.New("cmt")
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE task_comment SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id, task_id = $task_id,
				author_principal_id = $author_principal_id, author_kind = $author_kind,
				body = $body;`,
			map[string]any{
				"id":                  commentID,
				"org_id":              orgID,
				"workspace_id":        resolvedWorkspace,
				"project_id":          projectID,
				"task_id":             taskID,
				"author_principal_id": actor.PrincipalID,
				"author_kind":         actor.Kind,
				"body":                cleanBody,
			}); err != nil {
			return fmt.Errorf("work: create task comment: %w", err)
		}
		comment, err := selectTaskCommentTx(ctx, tx, orgID, projectID, taskID, commentID)
		if err != nil {
			return err
		}
		auditMeta := map[string]any{
			"organization_id": orgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      projectID,
			"task_id":         taskID,
			"comment_id":      commentID,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.comment.create",
			ResourceType:     "task",
			ResourceID:       taskID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.comment.create",
				EntityType: "task",
				EntityID:   taskID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = comment
		return nil
	})
	if err != nil {
		return TaskComment{}, err
	}
	return result, nil
}

const taskCommentProjection = `record::id(id) AS id, org_id, workspace_id, project_id, task_id,
	author_principal_id, author_kind, body,
	type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

func selectTaskCommentTx(ctx context.Context, tx *store.Tx, orgID, projectID, taskID, commentID string) (TaskComment, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+taskCommentProjection+` FROM task_comment
			WHERE id = type::record('task_comment', $comment_id) AND org_id = $org_id
				AND project_id = $project_id AND task_id = $task_id LIMIT 1;`,
		map[string]any{"comment_id": commentID, "org_id": orgID, "project_id": projectID, "task_id": taskID})
	if err != nil {
		return TaskComment{}, fmt.Errorf("work: read task comment: %w", err)
	}
	if len(rows) == 0 {
		return TaskComment{}, apperr.NotFound("task comment not found")
	}
	return decodeTaskComment(rows[0]), nil
}

func decodeTaskComment(row map[string]any) TaskComment {
	return TaskComment{
		ID:                stringValue(row["id"]),
		OrgID:             stringValue(row["org_id"]),
		WorkspaceID:       stringValue(row["workspace_id"]),
		ProjectID:         stringValue(row["project_id"]),
		TaskID:            stringValue(row["task_id"]),
		AuthorPrincipalID: stringValue(row["author_principal_id"]),
		AuthorKind:        stringValue(row["author_kind"]),
		Body:              stringValue(row["body"]),
		CreatedAt:         stringValue(row["created_at"]),
		UpdatedAt:         stringValue(row["updated_at"]),
	}
}

// ListTaskComments returns comments for a task in chronological order.
func (s *Service) ListTaskComments(ctx context.Context, actor events.Actor, orgID, projectID, taskID string) ([]TaskComment, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, err
	}
	if err := validateTaskReferenceStore(ctx, s, orgID, projectID, taskID); err != nil {
		return nil, err
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+taskCommentProjection+` FROM task_comment
			WHERE org_id = $org_id AND project_id = $project_id AND task_id = $task_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "task_id": taskID})
	if err != nil {
		return nil, fmt.Errorf("work: list task comments: %w", err)
	}
	out := make([]TaskComment, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeTaskComment(row))
	}
	return out, nil
}

// ListTaskActivity returns task-scoped audit entries for the activity feed,
// excluding comments (which are returned by ListTaskComments).
func (s *Service) ListTaskActivity(ctx context.Context, actor events.Actor, orgID, projectID, taskID string) ([]TaskActivity, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, err
	}
	if err := validateTaskReferenceStore(ctx, s, orgID, projectID, taskID); err != nil {
		return nil, err
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT record::id(id) AS id, resource_id AS task_id, action, actor_principal_id, actor_kind, metadata_json,
			type::string(created_at) AS created_at
			FROM audit_event
			WHERE org_id = $org_id AND project_id = $project_id
				AND resource_type = 'task' AND resource_id = $task_id
				AND action != 'task.comment.create'
			ORDER BY created_at ASC, id ASC LIMIT 200;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "task_id": taskID})
	if err != nil {
		return nil, fmt.Errorf("work: list task activity: %w", err)
	}
	out := make([]TaskActivity, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeTaskActivity(row))
	}
	return out, nil
}

func decodeTaskActivity(row map[string]any) TaskActivity {
	return TaskActivity{
		ID:               stringValue(row["id"]),
		TaskID:           stringValue(row["task_id"]),
		Action:           stringValue(row["action"]),
		ActorPrincipalID: stringValue(row["actor_principal_id"]),
		ActorKind:        stringValue(row["actor_kind"]),
		MetadataJSON:     stringValue(row["metadata_json"]),
		CreatedAt:        stringValue(row["created_at"]),
	}
}

// ListProjectActivity returns recent task-scoped audit activity for the
// project, newest first, excluding comments (see ListProjectRecentComments).
func (s *Service) ListProjectActivity(ctx context.Context, actor events.Actor, orgID, projectID string, limit int) ([]TaskActivity, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT record::id(id) AS id, resource_id AS task_id, action, actor_principal_id, actor_kind, metadata_json,
			type::string(created_at) AS created_at
			FROM audit_event
			WHERE org_id = $org_id AND project_id = $project_id
				AND resource_type = 'task' AND action != 'task.comment.create'
			ORDER BY created_at DESC, id DESC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("work: list project activity: %w", err)
	}
	out := make([]TaskActivity, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeTaskActivity(row))
	}
	return out, nil
}

// ListProjectRecentComments returns the latest comments across project tasks,
// newest first.
func (s *Service) ListProjectRecentComments(ctx context.Context, actor events.Actor, orgID, projectID string, limit int) ([]TaskComment, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+taskCommentProjection+` FROM task_comment
			WHERE org_id = $org_id AND project_id = $project_id
			ORDER BY created_at DESC, id DESC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("work: list project recent comments: %w", err)
	}
	out := make([]TaskComment, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeTaskComment(row))
	}
	return out, nil
}

// ListTaskTimeEntries returns tracked time entries for one task.
func (s *Service) ListTaskTimeEntries(ctx context.Context, actor events.Actor, orgID, projectID, taskID string) ([]TimeEntry, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return nil, err
	}
	if err := validateTaskReferenceStore(ctx, s, orgID, projectID, taskID); err != nil {
		return nil, err
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+timeEntryProjection+` FROM time_entry
			WHERE org_id = $org_id AND project_id = $project_id AND task_id = $task_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "task_id": taskID})
	if err != nil {
		return nil, fmt.Errorf("work: list task time entries: %w", err)
	}
	out := make([]TimeEntry, 0, len(rows))
	for _, row := range rows {
		entry, err := decodeTimeEntry(row)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, nil
}

func validateTaskReferenceStore(ctx context.Context, s *Service, orgID, projectID, taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return apperr.Invalid("task_id is required")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT record::id(id) AS id FROM task
			WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"task_id": taskID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return fmt.Errorf("work: read task reference: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("task not found")
	}
	return nil
}
