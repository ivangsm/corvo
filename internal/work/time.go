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

const maxTimeEntryDurationSeconds = 10 * 365 * 24 * 60 * 60

func validateTaskReferenceTx(ctx context.Context, tx *store.Tx, orgID, projectID, taskID, notFoundMessage string) error {
	if taskID == "" {
		return nil
	}
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM task
			WHERE id = type::record('task', $task_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"task_id": taskID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return fmt.Errorf("work: read task reference: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound(notFoundMessage)
	}
	return nil
}

// AddTimeEntry records a manual time entry for the acting principal, with
// actor_kind taken from the actor. DurationSeconds must be positive (and at
// most ten years). TaskID is optional; when nonblank the task must exist in
// the same project. If StartedAt is nil both StartedAt and EndedAt are set to
// the current UTC time and DurationSeconds is stored as given; otherwise the
// entry starts at StartedAt (UTC) and ends DurationSeconds later. Blank notes
// are stored as NONE. The entry source is "manual" and actor provenance comes
// from the events.Actor, not the input.
func (s *Service) AddTimeEntry(ctx context.Context, actor events.Actor, meta events.Meta, in TimeEntryInput) (TimeEntry, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return TimeEntry{}, err
	}
	if in.DurationSeconds <= 0 || in.DurationSeconds > maxTimeEntryDurationSeconds {
		return TimeEntry{}, apperr.Invalid("duration_seconds must be positive and within ten years")
	}
	redactedNotes, _ := redact.String(in.Notes)
	notes, err := cleanOptional("notes", redactedNotes, maxNotesLength)
	if err != nil {
		return TimeEntry{}, err
	}
	taskID, err := cleanOptional("task_id", in.TaskID, 200)
	if err != nil {
		return TimeEntry{}, err
	}
	duration := time.Duration(in.DurationSeconds) * time.Second
	startedAt := time.Now().UTC()
	endedAt := startedAt
	if in.StartedAt != nil {
		startedAt = in.StartedAt.UTC()
		endedAt = startedAt.Add(duration)
	}

	var result TimeEntry
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		if err := validateTaskReferenceTx(ctx, tx, in.OrgID, in.ProjectID, taskID, "task not found"); err != nil {
			return err
		}
		entryID, err := newID(id.PrefixTimeEntry)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE time_entry SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id,
				task_id = IF $task_id = '' THEN NONE ELSE $task_id END,
				actor_principal_id = $actor_principal_id, actor_kind = $actor_kind,
				source = 'manual', started_at = $started_at, ended_at = $ended_at,
				duration_seconds = $duration_seconds,
				notes = IF $notes = '' THEN NONE ELSE $notes END;`,
			map[string]any{
				"id":                 entryID,
				"org_id":             in.OrgID,
				"workspace_id":       resolvedWorkspace,
				"project_id":         in.ProjectID,
				"task_id":            taskID,
				"actor_principal_id": actor.PrincipalID,
				"actor_kind":         actor.Kind,
				"started_at":         startedAt,
				"ended_at":           endedAt,
				"duration_seconds":   in.DurationSeconds,
				"notes":              notes,
			}); err != nil {
			return fmt.Errorf("work: create manual time entry: %w", err)
		}

		entry, err := selectTimeEntryTx(ctx, tx, in.OrgID, in.ProjectID, entryID)
		if err != nil {
			return err
		}

		auditMeta := map[string]any{
			"organization_id":    in.OrgID,
			"workspace_id":       resolvedWorkspace,
			"project_id":         in.ProjectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "manual",
			"duration_seconds":   in.DurationSeconds,
			"started_at":         startedAt.Format(time.RFC3339Nano),
			"ended_at":           endedAt.Format(time.RFC3339Nano),
		}
		outboxPayload := map[string]any{
			"organization_id":    in.OrgID,
			"workspace_id":       resolvedWorkspace,
			"project_id":         in.ProjectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "manual",
			"duration_seconds":   in.DurationSeconds,
		}
		if taskID != "" {
			auditMeta["task_id"] = taskID
			outboxPayload["task_id"] = taskID
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "time.entry.add",
			ResourceType:     "time_entry",
			ResourceID:       entryID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "time.entry.add",
				EntityType: "time_entry",
				EntityID:   entryID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = entry
		return nil
	})
	if err != nil {
		return TimeEntry{}, err
	}
	return result, nil
}

// StartTimer starts a live timer for the acting principal in the project.
// TaskID is optional; when nonblank the task must exist in the same project.
// A principal may have at most one active timer (ended_at NONE) per project;
// starting another one returns apperr.Conflict. The entry has source "timer",
// EndedAt nil and DurationSeconds zero.
func (s *Service) StartTimer(ctx context.Context, actor events.Actor, meta events.Meta, in TimerInput) (TimeEntry, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return TimeEntry{}, err
	}
	redactedNotes, _ := redact.String(in.Notes)
	notes, err := cleanOptional("notes", redactedNotes, maxNotesLength)
	if err != nil {
		return TimeEntry{}, err
	}
	taskID, err := cleanOptional("task_id", in.TaskID, 200)
	if err != nil {
		return TimeEntry{}, err
	}

	var result TimeEntry
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		resolvedWorkspace, err := resolveWorkspace(project, in.WorkspaceID)
		if err != nil {
			return err
		}
		if err := validateTaskReferenceTx(ctx, tx, in.OrgID, in.ProjectID, taskID, "task not found"); err != nil {
			return err
		}
		// Fast-path rejection keeps retries from contending on the project lock
		// when an active timer already exists.
		active, err := activeTimerTx(ctx, tx, in.OrgID, in.ProjectID, actor.PrincipalID)
		if err != nil {
			return err
		}
		if active {
			return apperr.Conflict("active timer already exists")
		}
		// Serialize timer starts for this project on the project row so two
		// concurrent requests cannot both observe "no active timer" and insert
		// separate active rows. The write is transactional; no lock row or
		// cleanup state persists on stop or rollback.
		if err := tx.Exec(ctx,
			`UPDATE project SET updated_at = time::now()
				WHERE id = type::record('project', $project_id) AND org_id = $org_id;`,
			map[string]any{"project_id": in.ProjectID, "org_id": in.OrgID}); err != nil {
			return fmt.Errorf("work: lock project for timer start: %w", err)
		}
		active, err = activeTimerTx(ctx, tx, in.OrgID, in.ProjectID, actor.PrincipalID)
		if err != nil {
			return err
		}
		if active {
			return apperr.Conflict("active timer already exists")
		}

		entryID, err := newID(id.PrefixTimeEntry)
		if err != nil {
			return err
		}
		startedAt := time.Now().UTC()
		if err := tx.Exec(ctx,
			`CREATE time_entry SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				project_id = $project_id,
				task_id = IF $task_id = '' THEN NONE ELSE $task_id END,
				actor_principal_id = $actor_principal_id, actor_kind = $actor_kind,
				source = 'timer', started_at = $started_at, ended_at = NONE,
				duration_seconds = 0,
				notes = IF $notes = '' THEN NONE ELSE $notes END;`,
			map[string]any{
				"id":                 entryID,
				"org_id":             in.OrgID,
				"workspace_id":       resolvedWorkspace,
				"project_id":         in.ProjectID,
				"task_id":            taskID,
				"actor_principal_id": actor.PrincipalID,
				"actor_kind":         actor.Kind,
				"started_at":         startedAt,
				"notes":              notes,
			}); err != nil {
			return fmt.Errorf("work: start timer: %w", err)
		}

		entry, err := selectTimeEntryTx(ctx, tx, in.OrgID, in.ProjectID, entryID)
		if err != nil {
			return err
		}

		auditMeta := map[string]any{
			"organization_id":    in.OrgID,
			"workspace_id":       resolvedWorkspace,
			"project_id":         in.ProjectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "timer",
			"started_at":         startedAt.Format(time.RFC3339Nano),
		}
		outboxPayload := map[string]any{
			"organization_id":    in.OrgID,
			"workspace_id":       resolvedWorkspace,
			"project_id":         in.ProjectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "timer",
		}
		if taskID != "" {
			auditMeta["task_id"] = taskID
			outboxPayload["task_id"] = taskID
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      resolvedWorkspace,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "time.timer.start",
			ResourceType:     "time_entry",
			ResourceID:       entryID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "time.timer.start",
				EntityType: "time_entry",
				EntityID:   entryID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = entry
		return nil
	})
	if err != nil {
		return TimeEntry{}, err
	}
	return result, nil
}

// StopTimer stops an active timer owned by the acting principal. Only the
// principal that started the timer may stop it (others receive Forbidden);
// already-stopped entries return Conflict. EndedAt is set to the current UTC
// time and DurationSeconds is the elapsed whole seconds, floored at 1.
func (s *Service) StopTimer(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, entryID string) (TimeEntry, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return TimeEntry{}, err
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return TimeEntry{}, apperr.Invalid("entry_id is required")
	}

	var result TimeEntry
	err := s.withTx(ctx, orgID, func(tx *store.Tx) error {
		project, err := loadProjectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		entry, err := selectTimeEntryTx(ctx, tx, orgID, projectID, entryID)
		if err != nil {
			return err
		}
		if entry.ActorPrincipalID != actor.PrincipalID {
			return apperr.Forbidden("time entry belongs to another actor")
		}
		if entry.Source != "timer" {
			return apperr.Conflict("time entry is not a timer")
		}
		if entry.EndedAt != nil {
			return apperr.Conflict("timer is not active")
		}
		startedAt, err := time.Parse(time.RFC3339Nano, entry.StartedAt)
		if err != nil {
			return fmt.Errorf("work: parse timer started_at %q: %w", entry.StartedAt, err)
		}
		endedAt := time.Now().UTC()
		duration := int(endedAt.Sub(startedAt) / time.Second)
		if duration < 1 {
			duration = 1
		}
		if err := tx.Exec(ctx,
			`UPDATE time_entry SET ended_at = $ended_at, duration_seconds = $duration_seconds,
				updated_at = time::now()
				WHERE id = type::record('time_entry', $entry_id) AND org_id = $org_id AND project_id = $project_id
					AND ended_at = NONE;`,
			map[string]any{
				"entry_id":         entryID,
				"org_id":           orgID,
				"project_id":       projectID,
				"ended_at":         endedAt,
				"duration_seconds": duration,
			}); err != nil {
			return fmt.Errorf("work: stop timer: %w", err)
		}
		updated, err := selectTimeEntryTx(ctx, tx, orgID, projectID, entryID)
		if err != nil {
			return err
		}
		if updated.EndedAt == nil {
			return fmt.Errorf("work: timer %s stop raced with another writer: %w", entryID, errRetryTx)
		}
		recordedEndedAt, err := time.Parse(time.RFC3339Nano, *updated.EndedAt)
		if err != nil {
			return fmt.Errorf("work: parse timer ended_at %q: %w", *updated.EndedAt, err)
		}
		if !recordedEndedAt.Equal(endedAt) || updated.DurationSeconds != duration {
			return fmt.Errorf("work: timer %s stop raced with another writer: %w", entryID, errRetryTx)
		}

		auditMeta := map[string]any{
			"organization_id":    orgID,
			"workspace_id":       project.WorkspaceID,
			"project_id":         projectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "timer",
			"duration_seconds":   duration,
			"started_at":         entry.StartedAt,
			"ended_at":           endedAt.Format(time.RFC3339Nano),
		}
		outboxPayload := map[string]any{
			"organization_id":    orgID,
			"workspace_id":       project.WorkspaceID,
			"project_id":         projectID,
			"entry_id":           entryID,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"source":             "timer",
			"duration_seconds":   duration,
		}
		if updated.TaskID != nil {
			auditMeta["task_id"] = *updated.TaskID
			outboxPayload["task_id"] = *updated.TaskID
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      project.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "time.timer.stop",
			ResourceType:     "time_entry",
			ResourceID:       entryID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "time.timer.stop",
				EntityType: "time_entry",
				EntityID:   entryID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = updated
		return nil
	})
	if err != nil {
		return TimeEntry{}, err
	}
	return result, nil
}

func activeTimerTx(ctx context.Context, tx *store.Tx, orgID, projectID, actorPrincipalID string) (bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM time_entry
			WHERE org_id = $org_id AND project_id = $project_id
				AND actor_principal_id = $actor_principal_id AND ended_at = NONE LIMIT 1;`,
		map[string]any{
			"org_id":             orgID,
			"project_id":         projectID,
			"actor_principal_id": actorPrincipalID,
		})
	if err != nil {
		return false, fmt.Errorf("work: read active timer: %w", err)
	}
	return len(rows) > 0, nil
}

func selectTimeEntryTx(ctx context.Context, tx *store.Tx, orgID, projectID, entryID string) (TimeEntry, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+timeEntryProjection+` FROM time_entry
			WHERE id = type::record('time_entry', $entry_id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"entry_id": entryID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return TimeEntry{}, fmt.Errorf("work: read time entry: %w", err)
	}
	if len(rows) == 0 {
		return TimeEntry{}, apperr.NotFound("time entry not found")
	}
	return decodeTimeEntry(rows[0])
}
