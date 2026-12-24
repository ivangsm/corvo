// Package learning implements Corvo's structured capture observations,
// explicit feedback and mistake records, and reviewable lesson candidates.
// Every mutation writes its domain row together with an audit event and a
// durable outbox event in one SurrealDB transaction; retryable transaction
// conflicts are retried with bounded jittered backoff. This package never
// writes canonical memory tables.
package learning

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts = 8

	maxTokenLength        = 200
	maxKindLength         = 200
	maxSummaryLength      = 4000
	maxContentLength      = 20000
	maxMetadataJSONLength = 20000
	maxFeedbackNoteLength = 10000
	maxMistakeTextLength  = 10000
	maxLessonTitleLength  = 500
	maxLessonTextLength   = 10000
	maxReviewNoteLength   = 5000
	maxEvidenceItems      = 100
	maxEvidenceItemLength = 4000

	captureDedupeWindow = 24 * time.Hour
)

const (
	captureProjection = `record::id(id) AS id, org_id, workspace_id, project_id, source, kind,
		summary, content, dedupe_hash, status, metadata_json, created_by,
		type::string(created_at) AS created_at`
	feedbackProjection = `record::id(id) AS id, org_id, workspace_id, project_id,
		target_type, target_id, actor_principal_id, actor_kind, outcome, note,
		type::string(created_at) AS created_at`
	mistakeProjection = `record::id(id) AS id, org_id, workspace_id, project_id, task_id, run_id,
		reported_by_principal_id, reported_by_kind, root_cause, correction,
		recurrence_trigger, verification, status, scope,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	lessonProjection = `record::id(id) AS id, org_id, workspace_id, project_id, title, rule,
		condition_string, scope, evidence_json, status, proposed_by, reviewed_by,
		review_note,
		IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
)

// Service implements Corvo's learning and capture operations over a Store and
// events.Writer.
type Service struct {
	s *store.Store
	w *events.Writer
}

// New returns a Service backed by s. A nil writer uses events.NewWriter().
func New(s *store.Store, w *events.Writer) *Service {
	if w == nil {
		w = events.NewWriter()
	}
	return &Service{s: s, w: w}
}

func (s *Service) withTx(ctx context.Context, orgID string, fn func(tx *store.Tx) error) error {
	if s == nil || s.s == nil {
		return errors.New("learning: store is not configured")
	}
	if s.w == nil {
		s.w = events.NewWriter()
	}
	var lastErr error
	for attempt := 1; attempt <= maxTxAttempts; attempt++ {
		lastErr = s.s.OrgTx(ctx, orgID, fn)
		if lastErr == nil {
			return nil
		}
		if !store.IsConflict(lastErr) {
			return lastErr
		}
		if attempt == maxTxAttempts {
			break
		}
		if err := sleepContext(ctx, retryDelay(attempt)); err != nil {
			return fmt.Errorf("learning: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

func (s *Service) requireStore() (*store.Store, error) {
	if s == nil || s.s == nil {
		return nil, errors.New("learning: store is not configured")
	}
	return s.s, nil
}

func retryDelay(attempt int) time.Duration {
	base := 10 * time.Millisecond
	for i := 1; i < attempt && base < 100*time.Millisecond; i++ {
		base *= 2
	}
	if base > 100*time.Millisecond {
		base = 100 * time.Millisecond
	}
	jitter := time.Duration(rand.Int64N(int64(base/2) + 1))
	return base + jitter
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func requireActorOrg(actor events.Actor, orgID string) error {
	if strings.TrimSpace(orgID) == "" {
		return apperr.Invalid("org_id is required")
	}
	if actor.OrgID == "" || actor.OrgID != orgID {
		return apperr.Forbidden("actor is not allowed to access this organization")
	}
	if strings.TrimSpace(actor.PrincipalID) == "" {
		return apperr.Forbidden("actor principal is required")
	}
	if strings.TrimSpace(actor.Kind) == "" {
		return apperr.Forbidden("actor kind is required")
	}
	return nil
}

func requireAdminActor(actor events.Actor, orgID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if !events.IsAdminActor(actor) {
		return apperr.Forbidden("administrative human role (owner or admin) is required")
	}
	return nil
}

func hasDisallowedControl(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func cleanRequiredToken(field, raw string, maxLen int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must be valid UTF-8", field))
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func cleanOptionalToken(field, raw string, maxLen int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must be valid UTF-8", field))
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

// cleanText validates multiline user text. Newlines, carriage returns, and
// tabs are allowed; other control characters are rejected.
func cleanText(field, raw string, maxLen int, required bool) (string, error) {
	if !utf8.ValidString(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must be valid UTF-8", field))
	}
	if hasDisallowedControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if required && value == "" {
		return "", apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func redactAndCleanText(field, raw string, maxLen int, required bool) (string, bool, error) {
	redacted, changed := redactString(raw)
	cleaned, err := cleanText(field, redacted, maxLen, required)
	if err != nil {
		return "", changed, err
	}
	return cleaned, changed, nil
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("learning: generate %s id: %w", prefix, err)
	}
	return value, nil
}

func decodeRows(res *[]surrealdb.QueryResult[any], err error) ([]map[string]any, error) {
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, errors.New("query returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return nil, last.Error
	}
	switch value := last.Result.(type) {
	case nil:
		return nil, nil
	case []any:
		rows := make([]map[string]any, 0, len(value))
		for _, item := range value {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("unexpected row type %T", item)
			}
			rows = append(rows, row)
		}
		return rows, nil
	case []map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("unexpected result type %T", last.Result)
	}
}

type rowQuerier interface {
	Query(ctx context.Context, query string, vars map[string]any) (*[]surrealdb.QueryResult[any], error)
}

func queryRowsQ(ctx context.Context, q rowQuerier, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := q.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func queryAllRowsQ(ctx context.Context, q rowQuerier, query string, vars map[string]any) ([][]map[string]any, error) {
	res, err := q.Query(ctx, query, vars)
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, errors.New("query returned no result")
	}
	out := make([][]map[string]any, len(*res))
	for i := range *res {
		part := (*res)[i : i+1]
		rows, err := decodeRows(&part, nil)
		if err != nil {
			return nil, err
		}
		out[i] = rows
	}
	return out, nil
}

func queryRowsTx(ctx context.Context, tx *store.Tx, query string, vars map[string]any) ([]map[string]any, error) {
	return queryRowsQ(ctx, tx, query, vars)
}

func queryRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([]map[string]any, error) {
	return queryRowsQ(ctx, s, query, vars)
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func optionalString(row map[string]any, key string) *string {
	v, ok := row[key]
	if !ok || v == nil {
		return nil
	}
	s := stringValue(v)
	return &s
}

func validateOrgExists(ctx context.Context, q rowQuerier, orgID string) error {
	rows, err := queryRowsQ(ctx, q,
		`SELECT record::id(id) AS id FROM organization WHERE id = type::record('organization', $org_id) LIMIT 1;`,
		map[string]any{"org_id": orgID})
	if err != nil {
		return fmt.Errorf("learning: read organization: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("organization not found")
	}
	return nil
}

func validateWorkspaceBelongsToOrg(ctx context.Context, q rowQuerier, orgID, workspaceID string) error {
	rows, err := queryRowsQ(ctx, q,
		`SELECT record::id(id) AS id FROM workspace
			WHERE id = type::record('workspace', $workspace_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"workspace_id": workspaceID, "org_id": orgID})
	if err != nil {
		return fmt.Errorf("learning: read workspace: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("workspace not found")
	}
	return nil
}

func validateProjectBelongsToOrg(ctx context.Context, q rowQuerier, orgID, projectID string) (string, error) {
	rows, err := queryRowsQ(ctx, q,
		`SELECT record::id(id) AS id, workspace_id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return "", fmt.Errorf("learning: read project: %w", err)
	}
	if len(rows) == 0 {
		return "", apperr.NotFound("project not found")
	}
	return stringValue(rows[0]["workspace_id"]), nil
}

// validateTenantScope checks that the organization exists and that any supplied
// workspace and project belong to it. When both are supplied, the project must
// belong to the supplied workspace. All required lookups are sent as one
// multi-statement query round-trip; validation precedence is unchanged.
func validateTenantScope(ctx context.Context, q rowQuerier, orgID, workspaceID, projectID string) error {
	_, err := validateTenantScopeWorkspace(ctx, q, orgID, workspaceID, projectID)
	return err
}

func validateTenantScopeWorkspace(ctx context.Context, q rowQuerier, orgID, workspaceID, projectID string) (string, error) {
	needProject := projectID != ""
	needWorkspace := workspaceID != ""
	query := `SELECT record::id(id) AS id FROM organization WHERE id = type::record('organization', $org_id) LIMIT 1;`
	if needProject {
		query += ` SELECT record::id(id) AS id, workspace_id FROM project WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`
	}
	if needWorkspace {
		query += ` SELECT record::id(id) AS id FROM workspace WHERE id = type::record('workspace', $workspace_id) AND org_id = $org_id LIMIT 1;`
	}
	results, err := queryAllRowsQ(ctx, q, query,
		map[string]any{"org_id": orgID, "workspace_id": workspaceID, "project_id": projectID})
	if err != nil {
		return "", fmt.Errorf("learning: validate tenant scope: %w", err)
	}
	idx := 0
	if len(results) < 1 || len(results[idx]) == 0 {
		return "", apperr.NotFound("organization not found")
	}
	idx++
	projectWorkspace := ""
	if needProject {
		if idx >= len(results) || len(results[idx]) == 0 {
			return "", apperr.NotFound("project not found")
		}
		projectWorkspace = stringValue(results[idx][0]["workspace_id"])
		idx++
	}
	if needWorkspace {
		if idx >= len(results) || len(results[idx]) == 0 {
			return "", apperr.NotFound("workspace not found")
		}
		if projectWorkspace != "" && projectWorkspace != workspaceID {
			return "", apperr.NotFound("workspace not found in project")
		}
	}
	if projectWorkspace != "" {
		return projectWorkspace, nil
	}
	return workspaceID, nil
}

func validateTaskReferenceInTenant(ctx context.Context, q rowQuerier, orgID, projectID, taskID string) error {
	query := `SELECT record::id(id) AS id FROM task WHERE id = type::record('task', $task_id) AND org_id = $org_id`
	vars := map[string]any{"task_id": taskID, "org_id": orgID}
	if projectID != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = projectID
	}
	query += ` LIMIT 1;`
	rows, err := queryRowsQ(ctx, q, query, vars)
	if err != nil {
		return fmt.Errorf("learning: read task reference: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("task not found")
	}
	return nil
}

func validateFeedbackTarget(ctx context.Context, q rowQuerier, orgID, workspaceID, projectID, targetType, targetID string) error {
	var table string
	switch strings.ToLower(strings.TrimSpace(targetType)) {
	case "memory", "memory_entry":
		table = "memory_entry"
	case "task":
		table = "task"
	case "lesson", "lesson_candidate":
		table = "lesson_candidate"
	case "instruction":
		table = "instruction"
	case "feedback", "feedback_record":
		table = "feedback_record"
	case "capture", "capture_event":
		table = "capture_event"
	case "mistake", "mistake_record":
		table = "mistake_record"
	case "conflict", "conflict_record":
		table = "conflict_record"
	default:
		return apperr.Invalid("target_type must be one of memory, task, lesson, instruction, feedback, capture, mistake, conflict")
	}
	rows, err := queryRowsQ(ctx, q,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id FROM `+table+`
			WHERE id = type::record('`+table+`', $target_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"target_id": targetID, "org_id": orgID})
	if err != nil {
		return fmt.Errorf("learning: read feedback target: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("feedback target not found")
	}
	targetProject := stringValue(rows[0]["project_id"])
	targetWorkspace := stringValue(rows[0]["workspace_id"])
	if projectID != "" && targetProject != "" && targetProject != projectID {
		return apperr.NotFound("feedback target not found")
	}
	if workspaceID != "" && targetWorkspace != "" && targetWorkspace != workspaceID {
		return apperr.NotFound("feedback target not found")
	}
	return nil
}

func decodeCapture(row map[string]any) CaptureEvent {
	return CaptureEvent{
		ID:           stringValue(row["id"]),
		OrgID:        stringValue(row["org_id"]),
		WorkspaceID:  optionalString(row, "workspace_id"),
		ProjectID:    optionalString(row, "project_id"),
		Source:       stringValue(row["source"]),
		Kind:         stringValue(row["kind"]),
		Summary:      stringValue(row["summary"]),
		Content:      stringValue(row["content"]),
		DedupeHash:   stringValue(row["dedupe_hash"]),
		Status:       stringValue(row["status"]),
		MetadataJSON: optionalString(row, "metadata_json"),
		CreatedBy:    stringValue(row["created_by"]),
		CreatedAt:    stringValue(row["created_at"]),
	}
}

func decodeFeedback(row map[string]any) FeedbackRecord {
	return FeedbackRecord{
		ID:               stringValue(row["id"]),
		OrgID:            stringValue(row["org_id"]),
		WorkspaceID:      optionalString(row, "workspace_id"),
		ProjectID:        optionalString(row, "project_id"),
		TargetType:       stringValue(row["target_type"]),
		TargetID:         stringValue(row["target_id"]),
		ActorPrincipalID: stringValue(row["actor_principal_id"]),
		ActorKind:        stringValue(row["actor_kind"]),
		Outcome:          stringValue(row["outcome"]),
		Note:             stringValue(row["note"]),
		CreatedAt:        stringValue(row["created_at"]),
	}
}

func decodeMistake(row map[string]any) MistakeRecord {
	return MistakeRecord{
		ID:                    stringValue(row["id"]),
		OrgID:                 stringValue(row["org_id"]),
		WorkspaceID:           optionalString(row, "workspace_id"),
		ProjectID:             optionalString(row, "project_id"),
		TaskID:                optionalString(row, "task_id"),
		RunID:                 optionalString(row, "run_id"),
		ReportedByPrincipalID: stringValue(row["reported_by_principal_id"]),
		ReportedByKind:        stringValue(row["reported_by_kind"]),
		RootCause:             stringValue(row["root_cause"]),
		Correction:            stringValue(row["correction"]),
		RecurrenceTrigger:     stringValue(row["recurrence_trigger"]),
		Verification:          stringValue(row["verification"]),
		Status:                stringValue(row["status"]),
		Scope:                 stringValue(row["scope"]),
		CreatedAt:             stringValue(row["created_at"]),
		UpdatedAt:             stringValue(row["updated_at"]),
	}
}

func decodeLesson(row map[string]any) Lesson {
	return Lesson{
		ID:           stringValue(row["id"]),
		OrgID:        stringValue(row["org_id"]),
		WorkspaceID:  optionalString(row, "workspace_id"),
		ProjectID:    optionalString(row, "project_id"),
		Title:        stringValue(row["title"]),
		Rule:         stringValue(row["rule"]),
		Condition:    stringValue(row["condition_string"]),
		Scope:        stringValue(row["scope"]),
		Status:       stringValue(row["status"]),
		ProposedBy:   stringValue(row["proposed_by"]),
		EvidenceJSON: stringValue(row["evidence_json"]),
		ReviewedBy:   optionalString(row, "reviewed_by"),
		ReviewNote:   optionalString(row, "review_note"),
		ExpiresAt:    optionalString(row, "expires_at"),
		CreatedAt:    stringValue(row["created_at"]),
		UpdatedAt:    stringValue(row["updated_at"]),
	}
}
