package learning

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/evidence"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

func validateEvidence(items []string) ([]string, string, error) {
	if len(items) == 0 {
		return nil, "", apperr.Invalid("evidence must contain at least one item")
	}
	if len(items) > maxEvidenceItems {
		return nil, "", apperr.Invalid(fmt.Sprintf("evidence must contain at most %d items", maxEvidenceItems))
	}
	cleaned := make([]string, 0, len(items))
	for i, raw := range items {
		redacted, _ := redactString(raw)
		value, err := cleanText(fmt.Sprintf("evidence[%d]", i), redacted, maxEvidenceItemLength, true)
		if err != nil {
			return nil, "", err
		}
		cleaned = append(cleaned, value)
	}
	if err := evidence.ValidateDurability(cleaned); err != nil {
		return nil, "", err
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, "", fmt.Errorf("learning: encode evidence: %w", err)
	}
	return cleaned, string(encoded), nil
}

func scopeRank(scope string) int {
	switch scope {
	case "project":
		return 0
	case "workspace":
		return 1
	case "org":
		return 2
	default:
		return 3
	}
}

// ProposeLesson creates a lesson candidate in status "proposed". It requires
// at least one nonblank evidence reference and never writes canonical memory.
// Blank Scope defaults to "project"; project scope requires ProjectID,
// workspace scope requires WorkspaceID, and org scope requires only OrgID. The
// title, rule, condition, and evidence strings are redacted before storage.
func (s *Service) ProposeLesson(ctx context.Context, actor events.Actor, meta events.Meta, in ProposeLessonInput) (Lesson, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return Lesson{}, err
	}
	workspaceID, err := cleanOptionalToken("workspace_id", in.WorkspaceID, maxTokenLength)
	if err != nil {
		return Lesson{}, err
	}
	projectID, err := cleanOptionalToken("project_id", in.ProjectID, maxTokenLength)
	if err != nil {
		return Lesson{}, err
	}
	if !actor.AllowsScope(workspaceID, projectID, true) {
		return Lesson{}, apperr.Forbidden("token scope does not permit proposing lessons in this scope")
	}
	scope, err := normalizeScope(in.Scope)
	if err != nil {
		return Lesson{}, err
	}
	if err := validateScopeRequirement(scope, workspaceID, projectID); err != nil {
		return Lesson{}, err
	}
	title, _, err := redactAndCleanText("title", in.Title, maxLessonTitleLength, true)
	if err != nil {
		return Lesson{}, err
	}
	rule, _, err := redactAndCleanText("rule", in.Rule, maxLessonTextLength, true)
	if err != nil {
		return Lesson{}, err
	}
	condition, _, err := redactAndCleanText("condition", in.Condition, maxLessonTextLength, true)
	if err != nil {
		return Lesson{}, err
	}
	evidenceItems, evidenceJSON, err := validateEvidence(in.Evidence)
	if err != nil {
		return Lesson{}, err
	}
	hasExpires := in.ExpiresAt != nil
	var expiresValue time.Time
	if hasExpires {
		expiresValue = in.ExpiresAt.UTC()
	}

	var result Lesson
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}
		memoryScope := evidence.Scope{OrgID: in.OrgID}
		if scope == "project" {
			memoryScope.ProjectID = projectID
		}
		if err := evidence.VerifyMemoryReferences(ctx, tx, evidenceItems, memoryScope); err != nil {
			return err
		}
		lessonID, err := newID(id.PrefixLesson)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`CREATE lesson_candidate SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				title = $title,
				rule = $rule,
				condition_string = $condition_string,
				scope = $scope,
				evidence_json = $evidence_json,
				status = 'proposed',
				proposed_by = $proposed_by,
				reviewed_by = NONE,
				review_note = NONE,
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END RETURN AFTER;`,
			map[string]any{
				"id":               lessonID,
				"org_id":           in.OrgID,
				"workspace_id":     workspaceID,
				"project_id":       projectID,
				"title":            title,
				"rule":             rule,
				"condition_string": condition,
				"scope":            scope,
				"evidence_json":    evidenceJSON,
				"proposed_by":      actor.PrincipalID,
				"has_expires":      hasExpires,
				"expires_at":       expiresValue,
			})
		if err != nil {
			return fmt.Errorf("learning: create lesson candidate: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("learning: lesson candidate %s not found after create", lessonID)
		}
		lesson := decodeLesson(store.NormalizeRow(rows[0]))

		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    workspaceID,
			"project_id":      projectID,
			"lesson_id":       lesson.ID,
			"scope":           scope,
			"status":          lesson.Status,
			"proposed_by":     actor.PrincipalID,
			"evidence_count":  len(in.Evidence),
		}
		if hasExpires {
			auditMeta["expires_at"] = expiresValue.Format(time.RFC3339Nano)
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "lesson.propose",
			ResourceType:     "lesson_candidate",
			ResourceID:       lesson.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "lesson.proposed",
				EntityType: "lesson_candidate",
				EntityID:   lesson.ID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = lesson
		return nil
	})
	if err != nil {
		return Lesson{}, err
	}
	return result, nil
}

// ReviewLesson approves or rejects a proposed lesson. Decision must be
// "approve" (status -> active) or "reject" (status -> rejected). Only proposed
// lessons can be reviewed; other statuses return apperr.Conflict. The acting
// principal is recorded as reviewed_by; the optional note is redacted and
// stored as review_note (NONE when blank) and is never copied into audit or
// outbox metadata.
func (s *Service) ReviewLesson(ctx context.Context, actor events.Actor, meta events.Meta, in ReviewLessonInput) (Lesson, error) {
	if err := requireAdminActor(actor, in.OrgID); err != nil {
		return Lesson{}, err
	}
	lessonID, err := cleanRequiredToken("lesson_id", in.LessonID, maxTokenLength)
	if err != nil {
		return Lesson{}, err
	}
	decision, err := cleanRequiredToken("decision", in.Decision, maxTokenLength)
	if err != nil {
		return Lesson{}, err
	}
	var newStatus string
	switch decision {
	case "approve":
		newStatus = "active"
	case "reject":
		newStatus = "rejected"
	default:
		return Lesson{}, apperr.Invalid("decision must be approve or reject")
	}
	note, _, err := redactAndCleanText("note", in.Note, maxReviewNoteLength, false)
	if err != nil {
		return Lesson{}, err
	}

	var result Lesson
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		if err := validateOrgExists(ctx, tx, in.OrgID); err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+lessonProjection+` FROM lesson_candidate
				WHERE id = type::record('lesson_candidate', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": lessonID, "org_id": in.OrgID})
		if err != nil {
			return fmt.Errorf("learning: read lesson candidate: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("lesson not found")
		}
		existing := decodeLesson(rows[0])
		workspaceID := ptrValue(existing.WorkspaceID)
		projectID := ptrValue(existing.ProjectID)
		if !actor.AllowsScope(workspaceID, projectID, true) {
			return apperr.Forbidden("token scope does not permit reviewing this lesson")
		}
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}
		if existing.Status != "proposed" {
			return apperr.Conflict(fmt.Sprintf("lesson cannot be reviewed from status %s", existing.Status))
		}
		if strings.EqualFold(strings.TrimSpace(actor.PrincipalID), strings.TrimSpace(existing.ProposedBy)) {
			return apperr.Forbidden("lesson proposer cannot review their own lesson")
		}
		updatedRows, err := queryRowsTx(ctx, tx,
			`UPDATE lesson_candidate SET
				status = $status,
				reviewed_by = $reviewed_by,
				review_note = IF $review_note = '' THEN NONE ELSE $review_note END,
				updated_at = time::now()
			WHERE id = type::record('lesson_candidate', $id) AND org_id = $org_id RETURN AFTER;`,
			map[string]any{
				"id":          lessonID,
				"org_id":      in.OrgID,
				"status":      newStatus,
				"reviewed_by": actor.PrincipalID,
				"review_note": note,
			})
		if err != nil {
			return fmt.Errorf("learning: review lesson candidate: %w", err)
		}
		if len(updatedRows) != 1 {
			return fmt.Errorf("learning: lesson candidate %s not found after review", lessonID)
		}
		updated := decodeLesson(store.NormalizeRow(updatedRows[0]))

		auditMeta := map[string]any{
			"organization_id": in.OrgID,
			"workspace_id":    workspaceID,
			"project_id":      projectID,
			"lesson_id":       updated.ID,
			"scope":           updated.Scope,
			"decision":        decision,
			"previous_status": existing.Status,
			"status":          updated.Status,
			"reviewed_by":     actor.PrincipalID,
			"note_length":     len(note),
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "lesson.review",
			ResourceType:     "lesson_candidate",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "lesson.reviewed",
				EntityType: "lesson_candidate",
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
		return Lesson{}, err
	}
	return result, nil
}

// ListActiveLessons returns active, non-expired lessons applicable to the
// supplied scope: org-scoped lessons always apply; workspace-scoped lessons
// only when workspaceID is nonblank and matches; project-scoped lessons only
// when projectID is nonblank and matches. Supplied workspace/project values are
// validated against the organization. Results are ordered by specificity
// (project, workspace, org), then created_at ASC, then id ASC. The returned
// slice is always non-nil.
func (s *Service) ListActiveLessons(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]Lesson, error) {
	items, _, err := s.ListActiveLessonsPage(ctx, actor, orgID, workspaceID, projectID, defaultListLimit, 0)
	return items, err
}

// ListActiveLessonsWithLimit is ListActiveLessons with an explicit bounded
// result limit (default 200, capped at 200).
func (s *Service) ListActiveLessonsWithLimit(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string, limit int) ([]Lesson, error) {
	items, _, err := s.ListActiveLessonsPage(ctx, actor, orgID, workspaceID, projectID, normalizeListLimitArg([]int{limit}), 0)
	return items, err
}

// ListActiveLessonsPage returns one ordered page of active lessons and reports
// whether more matching lessons exist after this page. The full applicable set
// is ordered in Go by scope specificity, created_at, and id before slicing so
// pagination is deterministic regardless of storage order.
func (s *Service) ListActiveLessonsPage(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string, limit, offset int) ([]Lesson, bool, error) {
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	items, err := s.listActiveLessons(ctx, actor, orgID, workspaceID, projectID)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(items) > limit+offset
	if offset >= len(items) {
		return []Lesson{}, false, nil
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end], hasMore, nil
}

func (s *Service) listActiveLessons(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]Lesson, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	cleanWorkspaceID, err := cleanOptionalToken("workspace_id", workspaceID, maxTokenLength)
	if err != nil {
		return nil, err
	}
	cleanProjectID, err := cleanOptionalToken("project_id", projectID, maxTokenLength)
	if err != nil {
		return nil, err
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, err
	}
	wsID, err := validateTenantScopeWorkspace(ctx, st, orgID, cleanWorkspaceID, cleanProjectID)
	if err != nil {
		return nil, err
	}
	if !actor.AllowsScope(wsID, cleanProjectID, false) {
		return nil, apperr.Forbidden("token scope does not permit reading active lessons in this scope")
	}

	rows, err := queryRows(ctx, st,
		`SELECT `+lessonProjection+` FROM lesson_candidate
			WHERE org_id = $org_id AND status = 'active'
			AND (expires_at = NONE OR expires_at > time::now())
			AND (
				scope = 'org'
				OR (scope = 'workspace' AND $workspace_id != '' AND workspace_id = $workspace_id)
				OR (scope = 'project' AND $project_id != '' AND project_id = $project_id)
			);`,
		map[string]any{
			"org_id":       orgID,
			"workspace_id": cleanWorkspaceID,
			"project_id":   cleanProjectID,
		})
	if err != nil {
		return nil, fmt.Errorf("learning: list active lessons: %w", err)
	}
	out := make([]Lesson, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeLesson(row))
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := scopeRank(out[i].Scope), scopeRank(out[j].Scope)
		if ri != rj {
			return ri < rj
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ListProposedLessons returns lesson candidates in status "proposed" for orgID
// ordered by created_at ASC then id ASC. When projectID is nonblank it must
// belong to orgID and results are restricted to lessons scoped to that project;
// blank returns all proposed lessons in the organization. The returned slice is
// always non-nil. An optional limit defaults to 200 and is capped at 200.
func (s *Service) ListProposedLessons(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]Lesson, error) {
	items, _, err := s.ListProposedLessonsPage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

// ListProposedLessonsPage returns one ordered page of proposed lesson
// candidates and reports whether more candidates exist after this page.
func (s *Service) ListProposedLessonsPage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]Lesson, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	cleanProjectID, err := cleanOptionalToken("project_id", projectID, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, false, err
	}
	if err := validateOrgExists(ctx, st, orgID); err != nil {
		return nil, false, err
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	query := `SELECT ` + lessonProjection + ` FROM lesson_candidate
		WHERE org_id = $org_id AND status = 'proposed'`
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if cleanProjectID != "" {
		wsID, err := validateProjectBelongsToOrg(ctx, st, orgID, cleanProjectID)
		if err != nil {
			return nil, false, err
		}
		if !actor.AllowsScope(wsID, cleanProjectID, false) {
			return nil, false, apperr.Forbidden("token scope does not permit reading proposed lessons in this scope")
		}
		query += ` AND project_id = $project_id`
		vars["project_id"] = cleanProjectID
	} else if !actor.AllowsScope("", "", false) {
		return nil, false, apperr.Forbidden("token scope does not permit reading org-wide proposed lessons")
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("learning: list proposed lessons: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]Lesson, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeLesson(row))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, hasMore, nil
}

// RetireLesson retires an active lesson. Only active lessons can be retired;
// proposed, rejected, already retired, or unknown-status lessons return
// apperr.Conflict. The acting principal is recorded as reviewed_by, the
// optional note is redacted and replaced in review_note (NONE when blank), and
// audit/outbox metadata never contains the note text.
func (s *Service) RetireLesson(ctx context.Context, actor events.Actor, meta events.Meta, orgID, lessonID, note string) (Lesson, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Lesson{}, err
	}
	cleanLessonID, err := cleanRequiredToken("lesson_id", lessonID, maxTokenLength)
	if err != nil {
		return Lesson{}, err
	}
	cleanNote, _, err := redactAndCleanText("note", note, maxReviewNoteLength, false)
	if err != nil {
		return Lesson{}, err
	}

	var result Lesson
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		if err := validateOrgExists(ctx, tx, orgID); err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+lessonProjection+` FROM lesson_candidate
				WHERE id = type::record('lesson_candidate', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": cleanLessonID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("learning: read lesson candidate: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("lesson not found")
		}
		existing := decodeLesson(rows[0])
		workspaceID := ptrValue(existing.WorkspaceID)
		projectID := ptrValue(existing.ProjectID)
		if !actor.AllowsScope(workspaceID, projectID, true) {
			return apperr.Forbidden("token scope does not permit retiring this lesson")
		}
		if err := validateTenantScope(ctx, tx, orgID, workspaceID, projectID); err != nil {
			return err
		}
		if existing.Status != "active" {
			return apperr.Conflict(fmt.Sprintf("lesson cannot be retired from status %s", existing.Status))
		}
		updatedRows, err := queryRowsTx(ctx, tx,
			`UPDATE lesson_candidate SET
				status = 'retired',
				reviewed_by = $reviewed_by,
				review_note = IF $review_note = '' THEN NONE ELSE $review_note END,
				updated_at = time::now()
			WHERE id = type::record('lesson_candidate', $id) AND org_id = $org_id RETURN AFTER;`,
			map[string]any{
				"id":          cleanLessonID,
				"org_id":      orgID,
				"reviewed_by": actor.PrincipalID,
				"review_note": cleanNote,
			})
		if err != nil {
			return fmt.Errorf("learning: retire lesson candidate: %w", err)
		}
		if len(updatedRows) != 1 {
			return fmt.Errorf("learning: lesson candidate %s not found after retire", cleanLessonID)
		}
		updated := decodeLesson(store.NormalizeRow(updatedRows[0]))

		auditMeta := map[string]any{
			"organization_id": orgID,
			"workspace_id":    workspaceID,
			"project_id":      projectID,
			"lesson_id":       updated.ID,
			"scope":           updated.Scope,
			"previous_status": existing.Status,
			"status":          updated.Status,
			"reviewed_by":     actor.PrincipalID,
			"note_length":     len(cleanNote),
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "lesson.retire",
			ResourceType:     "lesson_candidate",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "lesson.retired",
				EntityType: "lesson_candidate",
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
		return Lesson{}, err
	}
	return result, nil
}
