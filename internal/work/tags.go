package work

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

var taskTagColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

const maxTaskTagNameLength = 50

type defaultTaskTag struct {
	Name  string
	Color string
}

// RecommendedTaskTags is the starter tag set seeded for projects that do not
// have any tag definitions yet.
var RecommendedTaskTags = []defaultTaskTag{
	{Name: "feature", Color: "#3b82f6"},
	{Name: "bug", Color: "#ef4444"},
	{Name: "improvement", Color: "#8b5cf6"},
	{Name: "needs-info", Color: "#f97316"},
	{Name: "external-report", Color: "#0ea5e9"},
	{Name: "design", Color: "#ec4899"},
	{Name: "qa", Color: "#14b8a6"},
	{Name: "debt", Color: "#eab308"},
	{Name: "docs", Color: "#06b6d4"},
	{Name: "blocked", Color: "#dc2626"},
}

const taskTagProjection = `record::id(id) AS id, org_id, workspace_id, project_id, name, color,
	type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

func decodeTaskTag(row map[string]any) TaskTag {
	return TaskTag{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
		ProjectID:   stringValue(row["project_id"]),
		Name:        stringValue(row["name"]),
		Color:       stringValue(row["color"]),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}
}

func validateTaskTagName(raw string) (string, error) {
	return cleanRequired("name", raw, maxTaskTagNameLength)
}

func validateTaskTagColor(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if !taskTagColorPattern.MatchString(value) {
		return "", apperr.Invalid("color must be a hex color like #3b82f6")
	}
	return strings.ToLower(value), nil
}

func ensureDefaultTaskTagsTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID string) error {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM task_tag
			WHERE org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return fmt.Errorf("work: check task tags: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	for _, def := range RecommendedTaskTags {
		tagID, err := id.New("tag")
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE task_tag SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id, name = $name, color = $color;`,
			map[string]any{
				"id":           tagID,
				"org_id":       orgID,
				"workspace_id": workspaceID,
				"project_id":   projectID,
				"name":         def.Name,
				"color":        def.Color,
			}); err != nil {
			return fmt.Errorf("work: seed task tag %q: %w", def.Name, err)
		}
	}
	return nil
}

func taskTagByNameTx(ctx context.Context, tx *store.Tx, orgID, projectID, name string) (*TaskTag, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+taskTagProjection+` FROM task_tag
			WHERE org_id = $org_id AND project_id = $project_id AND name = $name LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "name": name})
	if err != nil {
		return nil, fmt.Errorf("work: read task tag by name: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	tag := decodeTaskTag(rows[0])
	return &tag, nil
}

func ensureTaskTagByNameTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID, name string) error {
	existing, err := taskTagByNameTx(ctx, tx, orgID, projectID, name)
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}
	tagID, err := id.New("tag")
	if err != nil {
		return err
	}
	color := fallbackTagColor(name)
	if err := tx.Exec(ctx,
		`CREATE task_tag SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
			project_id = $project_id, name = $name, color = $color;`,
		map[string]any{
			"id":           tagID,
			"org_id":       orgID,
			"workspace_id": workspaceID,
			"project_id":   projectID,
			"name":         name,
			"color":        color,
		}); err != nil {
		return fmt.Errorf("work: create task tag %q: %w", name, err)
	}
	return nil
}

var fallbackTagColors = []string{
	"#3b82f6", "#ef4444", "#8b5cf6", "#f97316", "#0ea5e9",
	"#ec4899", "#14b8a6", "#eab308", "#06b6d4", "#dc2626",
}

func fallbackTagColor(name string) string {
	var hash uint32
	for _, r := range name {
		hash = hash*31 + uint32(r)
	}
	return fallbackTagColors[int(hash)%len(fallbackTagColors)]
}

// ListTaskTags returns the project tag catalog, seeding the recommended set
// when the project has no tags yet.
func (s *Service) ListTaskTags(ctx context.Context, actor events.Actor, orgID, projectID string) ([]TaskTag, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := s.requireStore(); err != nil {
		return nil, err
	}
	var tags []TaskTag
	err := s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		if err := ensureDefaultTaskTagsTx(ctx, tx, orgID, project.WorkspaceID, projectID); err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+taskTagProjection+` FROM task_tag
				WHERE org_id = $org_id AND project_id = $project_id
				ORDER BY name ASC;`,
			map[string]any{"org_id": orgID, "project_id": projectID})
		if err != nil {
			return fmt.Errorf("work: list task tags: %w", err)
		}
		tags = make([]TaskTag, 0, len(rows))
		for _, row := range rows {
			tags = append(tags, decodeTaskTag(row))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tags, nil
}

// CreateTaskTag creates a project-scoped tag definition.
func (s *Service) CreateTaskTag(ctx context.Context, actor events.Actor, meta events.Meta, in CreateTaskTagInput) (TaskTag, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return TaskTag{}, err
	}
	if err := s.requireStore(); err != nil {
		return TaskTag{}, err
	}
	name, err := validateTaskTagName(in.Name)
	if err != nil {
		return TaskTag{}, err
	}
	color, err := validateTaskTagColor(in.Color)
	if err != nil {
		return TaskTag{}, err
	}
	var result TaskTag
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		existing, err := taskTagByNameTx(ctx, tx, in.OrgID, in.ProjectID, name)
		if err != nil {
			return err
		}
		if existing != nil {
			return apperr.Conflict("tag already exists")
		}
		tagID, err := id.New("tag")
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE task_tag SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id, name = $name, color = $color;`,
			map[string]any{
				"id":           tagID,
				"org_id":       in.OrgID,
				"workspace_id": resolvedWorkspace,
				"project_id":   in.ProjectID,
				"name":         name,
				"color":        color,
			}); err != nil {
			return fmt.Errorf("work: create task tag: %w", err)
		}
		tag, err := selectTaskTagTx(ctx, tx, in.OrgID, in.ProjectID, tagID)
		if err != nil {
			return err
		}
		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      in.ProjectID,
			"tag_id":          tagID,
			"name":            name,
			"color":           color,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.tag.create",
			ResourceType:     "task_tag",
			ResourceID:       tagID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.tag.create",
				EntityType: "task_tag",
				EntityID:   tagID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = tag
		return nil
	})
	if err != nil {
		return TaskTag{}, err
	}
	return result, nil
}

func selectTaskTagTx(ctx context.Context, tx *store.Tx, orgID, projectID, tagID string) (TaskTag, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+taskTagProjection+` FROM task_tag
			WHERE id = type::record('task_tag', $tag_id) AND org_id = $org_id
				AND project_id = $project_id LIMIT 1;`,
		map[string]any{"tag_id": tagID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return TaskTag{}, fmt.Errorf("work: read task tag: %w", err)
	}
	if len(rows) == 0 {
		return TaskTag{}, apperr.NotFound("tag not found")
	}
	return decodeTaskTag(rows[0]), nil
}

// UpdateTaskTag updates a tag's name and/or color. Renaming rewrites the tag
// name in every task of the project inside the same transaction.
func (s *Service) UpdateTaskTag(ctx context.Context, actor events.Actor, meta events.Meta, in UpdateTaskTagInput) (TaskTag, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return TaskTag{}, err
	}
	if err := s.requireStore(); err != nil {
		return TaskTag{}, err
	}
	tagID := strings.TrimSpace(in.TagID)
	if tagID == "" {
		return TaskTag{}, apperr.Invalid("tag_id is required")
	}
	var result TaskTag
	err := s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		existing, err := selectTaskTagTx(ctx, tx, in.OrgID, in.ProjectID, tagID)
		if err != nil {
			return err
		}
		name := existing.Name
		color := existing.Color
		if in.Name != nil {
			cleanName, err := validateTaskTagName(*in.Name)
			if err != nil {
				return err
			}
			name = cleanName
		}
		if in.Color != nil {
			cleanColor, err := validateTaskTagColor(*in.Color)
			if err != nil {
				return err
			}
			color = cleanColor
		}
		if name != existing.Name {
			duplicate, err := taskTagByNameTx(ctx, tx, in.OrgID, in.ProjectID, name)
			if err != nil {
				return err
			}
			if duplicate != nil && duplicate.ID != existing.ID {
				return apperr.Conflict("tag already exists")
			}
		}
		if name == existing.Name && color == existing.Color {
			result = existing
			return nil
		}
		if _, err := queryRowsTx(ctx, tx,
			`UPDATE task_tag SET name = $name, color = $color, updated_at = time::now()
				WHERE id = type::record('task_tag', $tag_id) AND org_id = $org_id AND project_id = $project_id
				RETURN AFTER;`,
			map[string]any{
				"tag_id":     tagID,
				"org_id":     in.OrgID,
				"project_id": in.ProjectID,
				"name":       name,
				"color":      color,
			}); err != nil {
			return fmt.Errorf("work: update task tag: %w", err)
		}
		if name != existing.Name {
			if err := rewriteTaskTagNameTx(ctx, tx, in.OrgID, in.ProjectID, existing.Name, name); err != nil {
				return err
			}
		}
		tag, err := selectTaskTagTx(ctx, tx, in.OrgID, in.ProjectID, tagID)
		if err != nil {
			return err
		}
		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      in.ProjectID,
			"tag_id":          tagID,
			"old_name":        existing.Name,
			"new_name":        name,
			"old_color":       existing.Color,
			"new_color":       color,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.tag.update",
			ResourceType:     "task_tag",
			ResourceID:       tagID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.tag.update",
				EntityType: "task_tag",
				EntityID:   tagID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = tag
		return nil
	})
	if err != nil {
		return TaskTag{}, err
	}
	return result, nil
}

func rewriteTaskTagNameTx(ctx context.Context, tx *store.Tx, orgID, projectID, oldName, newName string) error {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id, tags_json FROM task
			WHERE org_id = $org_id AND project_id = $project_id AND tags_json != NONE;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return fmt.Errorf("work: list task tags for rewrite: %w", err)
	}
	for _, row := range rows {
		rawTags := optionalString(row, "tags_json")
		if rawTags == nil || strings.TrimSpace(*rawTags) == "" {
			continue
		}
		var tags []string
		if err := json.Unmarshal([]byte(*rawTags), &tags); err != nil {
			continue
		}
		changed := false
		for i, tag := range tags {
			if tag == oldName {
				tags[i] = newName
				changed = true
			}
		}
		if !changed {
			continue
		}
		raw, err := json.Marshal(tags)
		if err != nil {
			return fmt.Errorf("work: encode tags_json: %w", err)
		}
		if _, err := queryRowsTx(ctx, tx,
			`UPDATE task SET tags_json = $tags_json, updated_at = time::now()
				WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
				RETURN AFTER;`,
			map[string]any{
				"tags_json":  string(raw),
				"task_id":    stringValue(row["id"]),
				"org_id":     orgID,
				"project_id": projectID,
			}); err != nil {
			return fmt.Errorf("work: rewrite task tags: %w", err)
		}
	}
	return nil
}

func removeTaskTagTx(ctx context.Context, tx *store.Tx, orgID, projectID, name string) error {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id, tags_json FROM task
			WHERE org_id = $org_id AND project_id = $project_id AND tags_json != NONE;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return fmt.Errorf("work: list task tags for removal: %w", err)
	}
	for _, row := range rows {
		rawTags := optionalString(row, "tags_json")
		if rawTags == nil || strings.TrimSpace(*rawTags) == "" {
			continue
		}
		var tags []string
		if err := json.Unmarshal([]byte(*rawTags), &tags); err != nil {
			continue
		}
		filtered := make([]string, 0, len(tags))
		changed := false
		for _, tag := range tags {
			if tag == name {
				changed = true
				continue
			}
			filtered = append(filtered, tag)
		}
		if !changed {
			continue
		}
		raw, err := json.Marshal(filtered)
		if err != nil {
			return fmt.Errorf("work: encode tags_json: %w", err)
		}
		value := string(raw)
		if len(filtered) == 0 {
			if _, err := queryRowsTx(ctx, tx,
				`UPDATE task SET tags_json = NONE, updated_at = time::now()
					WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
					RETURN AFTER;`,
				map[string]any{"task_id": stringValue(row["id"]), "org_id": orgID, "project_id": projectID}); err != nil {
				return fmt.Errorf("work: remove task tag: %w", err)
			}
			continue
		}
		if _, err := queryRowsTx(ctx, tx,
			`UPDATE task SET tags_json = $tags_json, updated_at = time::now()
				WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id
				RETURN AFTER;`,
			map[string]any{"tags_json": value, "task_id": stringValue(row["id"]), "org_id": orgID, "project_id": projectID}); err != nil {
			return fmt.Errorf("work: remove task tag: %w", err)
		}
	}
	return nil
}

// DeleteTaskTag removes a tag definition and strips it from project tasks.
func (s *Service) DeleteTaskTag(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID, tagID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if err := s.requireStore(); err != nil {
		return err
	}
	tagID = strings.TrimSpace(tagID)
	if tagID == "" {
		return apperr.Invalid("tag_id is required")
	}
	return s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, workspaceID)
		if err != nil {
			return err
		}
		existing, err := selectTaskTagTx(ctx, tx, orgID, projectID, tagID)
		if err != nil {
			return err
		}
		if err := removeTaskTagTx(ctx, tx, orgID, projectID, existing.Name); err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`DELETE task_tag WHERE id = type::record('task_tag', $tag_id)
				AND org_id = $org_id AND project_id = $project_id RETURN BEFORE;`,
			map[string]any{"tag_id": tagID, "org_id": orgID, "project_id": projectID})
		if err != nil {
			return fmt.Errorf("work: delete task tag: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("tag not found")
		}
		auditMeta := map[string]any{
			"organization_id": orgID,
			"workspace_id":    resolvedWorkspace,
			"project_id":      projectID,
			"tag_id":          tagID,
			"name":            existing.Name,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "task.tag.delete",
			ResourceType:     "task_tag",
			ResourceID:       tagID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "task.tag.delete",
				EntityType: "task_tag",
				EntityID:   tagID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		return nil
	})
}
