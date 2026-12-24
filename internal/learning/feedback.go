package learning

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

var validFeedbackOutcomes = map[string]struct{}{
	"accepted":  {},
	"rejected":  {},
	"corrected": {},
}

// RecordFeedback records an explicit review outcome. The acting principal from
// events.Actor is stored as the reviewer, and the note is redacted before
// persistence; audit and outbox metadata never contain the note.
// ListFeedbackPage returns one newest-first page of feedback records for orgID
// (optionally filtered by projectID and outcome) and enforces token scope ACLs.
func (s *Service) ListFeedbackPage(ctx context.Context, actor events.Actor, orgID, projectID, outcome string, limit, offset int) ([]FeedbackRecord, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	cleanProjectID, err := cleanOptionalToken("project_id", projectID, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	cleanOutcome, err := cleanOptionalToken("outcome", outcome, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	if cleanOutcome != "" {
		if _, ok := validFeedbackOutcomes[cleanOutcome]; !ok {
			return nil, false, apperr.Invalid("outcome must be one of accepted, rejected, corrected")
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
		return nil, false, apperr.Forbidden("token scope does not permit reading feedback in this scope")
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	query := `SELECT ` + feedbackProjection + ` FROM feedback_record WHERE org_id = $org_id`
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if cleanProjectID != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = cleanProjectID
	}
	if cleanOutcome != "" {
		query += ` AND outcome = $outcome`
		vars["outcome"] = cleanOutcome
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("learning: list feedback: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]FeedbackRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeFeedback(store.NormalizeRow(row)))
	}
	return out, hasMore, nil
}

func (s *Service) RecordFeedback(ctx context.Context, actor events.Actor, meta events.Meta, in RecordFeedbackInput) (FeedbackRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return FeedbackRecord{}, err
	}
	workspaceID, err := cleanOptionalToken("workspace_id", in.WorkspaceID, maxTokenLength)
	if err != nil {
		return FeedbackRecord{}, err
	}
	projectID, err := cleanOptionalToken("project_id", in.ProjectID, maxTokenLength)
	if err != nil {
		return FeedbackRecord{}, err
	}
	if !actor.AllowsScope(workspaceID, projectID, true) {
		return FeedbackRecord{}, apperr.Forbidden("token scope does not permit recording feedback in this scope")
	}
	targetType, err := cleanRequiredToken("target_type", in.TargetType, maxTokenLength)
	if err != nil {
		return FeedbackRecord{}, err
	}
	targetID, err := cleanRequiredToken("target_id", in.TargetID, maxTokenLength)
	if err != nil {
		return FeedbackRecord{}, err
	}
	outcome, err := cleanRequiredToken("outcome", in.Outcome, maxTokenLength)
	if err != nil {
		return FeedbackRecord{}, err
	}
	if _, ok := validFeedbackOutcomes[outcome]; !ok {
		return FeedbackRecord{}, apperr.Invalid("outcome must be one of accepted, rejected, corrected")
	}
	note, _, err := redactAndCleanText("note", in.Note, maxFeedbackNoteLength, false)
	if err != nil {
		return FeedbackRecord{}, err
	}

	var result FeedbackRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}
		if err := validateFeedbackTarget(ctx, tx, in.OrgID, workspaceID, projectID, targetType, targetID); err != nil {
			return err
		}
		feedbackID, err := newID(id.PrefixFeedback)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`CREATE feedback_record SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				target_type = $target_type,
				target_id = $target_id,
				actor_principal_id = $actor_principal_id,
				actor_kind = $actor_kind,
				outcome = $outcome,
				note = $note RETURN AFTER;`,
			map[string]any{
				"id":                 feedbackID,
				"org_id":             in.OrgID,
				"workspace_id":       workspaceID,
				"project_id":         projectID,
				"target_type":        targetType,
				"target_id":          targetID,
				"actor_principal_id": actor.PrincipalID,
				"actor_kind":         actor.Kind,
				"outcome":            outcome,
				"note":               note,
			})
		if err != nil {
			return fmt.Errorf("learning: create feedback record: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("learning: feedback record %s not found after create", feedbackID)
		}
		record := decodeFeedback(store.NormalizeRow(rows[0]))

		auditMeta := map[string]any{
			"organization_id":    in.OrgID,
			"workspace_id":       workspaceID,
			"project_id":         projectID,
			"feedback_id":        record.ID,
			"target_type":        targetType,
			"target_id":          targetID,
			"outcome":            outcome,
			"actor_principal_id": actor.PrincipalID,
			"actor_kind":         actor.Kind,
			"note_length":        len(note),
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "feedback.record",
			ResourceType:     "feedback_record",
			ResourceID:       record.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "feedback.recorded",
				EntityType: "feedback_record",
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
		return FeedbackRecord{}, err
	}
	return result, nil
}
