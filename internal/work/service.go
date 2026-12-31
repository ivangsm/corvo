// Package work implements Corvo's project work workflow, tasks, leases with
// fencing, handoffs, time entries, and derived project statistics. Every
// mutation writes its domain rows together with audit and outbox events in one
// SurrealDB transaction; retryable transaction conflicts are retried with
// bounded jittered backoff.
package work

import (
	"context"
	"encoding/json"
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
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts      = 8
	maxClaimTxAttempts = 32
	autoClaimPageSize  = 200
	defaultListLimit   = 200
	maxListLimit       = 200

	maxWorkflowNameLength = 200
	maxStateNameLength    = 200
	maxTitleLength        = 500
	maxDescriptionLength  = 20000
	maxHandoffSummaryLen  = 20000
	maxOutcomeLength      = 50
	maxNotesLength        = 10000
	maxRationaleLength    = 5000
	maxEvidenceItems      = 100
	maxEvidenceItemLength = 4000
	maxLeaseTTL           = 24 * time.Hour

	prefixWorkflowVersion = "wfv"
	prefixTaskTransition  = "trn"
	prefixLease           = "lse"
)

const (
	workflowProjection = `record::id(id) AS id, org_id, workspace_id, project_id, name, version, definition_json,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

	taskProjection = `record::id(id) AS id, org_id, workspace_id, project_id, workflow_id, workflow_version,
		title, description, status, priority, IF position = NONE THEN 0 ELSE position END AS position,
		IF start_date = NONE THEN NONE ELSE type::string(start_date) END AS start_date,
		IF time_estimate_seconds = NONE THEN 0 ELSE time_estimate_seconds END AS time_estimate_seconds,
		IF sprint_points = NONE THEN 0 ELSE sprint_points END AS sprint_points,
		tags_json,
		parent_task_id, assignee_principal_id,
		IF due_at = NONE THEN NONE ELSE type::string(due_at) END AS due_at,
		lease_id, lease_owner_principal_id,
		IF lease_expires_at = NONE THEN NONE ELSE type::string(lease_expires_at) END AS lease_expires_at,
		(lease_id != NONE AND lease_expires_at != NONE AND lease_expires_at > time::now()) AS lease_active,
		attempts, created_by,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

	handoffProjection = `record::id(id) AS id, org_id, workspace_id, project_id, task_id, lease_id,
		author_principal_id, outcome, summary, evidence_json, type::string(created_at) AS created_at`

	timeEntryProjection = `record::id(id) AS id, org_id, workspace_id, project_id, task_id,
		actor_principal_id, actor_kind, source,
		type::string(started_at) AS started_at,
		IF ended_at = NONE THEN NONE ELSE type::string(ended_at) END AS ended_at,
		duration_seconds, notes,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
)

// errRetryTx marks a transaction whose conditional write observed a concurrent
// state change inside the transaction rather than at commit time. withTx treats
// it like a store conflict and retries with fresh state.
var errRetryTx = errors.New("work: retry transaction")

// Service implements project work operations over a Store and events.Writer.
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
	return s.withTxAttempts(ctx, orgID, maxTxAttempts, fn)
}

func (s *Service) withTxAttempts(ctx context.Context, orgID string, attempts int, fn func(tx *store.Tx) error) error {
	if s == nil || s.s == nil {
		return errors.New("work: store is not configured")
	}
	if s.w == nil {
		s.w = events.NewWriter()
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		lastErr = s.s.OrgTx(ctx, orgID, fn)
		if lastErr == nil {
			return nil
		}
		if !store.IsConflict(lastErr) && !errors.Is(lastErr, errRetryTx) {
			return lastErr
		}
		if attempt == attempts {
			break
		}
		if err := sleepContext(ctx, retryDelay(attempt)); err != nil {
			return fmt.Errorf("work: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

func normalizeListLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	if limit > maxListLimit {
		return maxListLimit
	}
	return limit
}

func (s *Service) requireStore() error {
	if s == nil || s.s == nil {
		return errors.New("work: store is not configured")
	}
	return nil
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

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// hasDisallowedMultilineControl forbids control characters except the
// standard line breaks and tabs used by multiline descriptions and comments.
func hasDisallowedMultilineControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) >= 0
}

func cleanOptionalMultiline(field, raw string, maxLen int) (string, error) {
	if hasDisallowedMultilineControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"))
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func cleanRequired(field, raw string, maxLen int) (string, error) {
	if hasControl(raw) {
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

func cleanOptional(field, raw string, maxLen int) (string, error) {
	if hasControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("work: generate %s id: %w", prefix, err)
	}
	return value, nil
}

type projectInfo struct {
	ID          string
	OrgID       string
	WorkspaceID string
}

func loadProjectTx(ctx context.Context, tx *store.Tx, orgID, projectID string) (projectInfo, error) {
	if strings.TrimSpace(projectID) == "" {
		return projectInfo{}, apperr.Invalid("project_id is required")
	}
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id, org_id, workspace_id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return projectInfo{}, fmt.Errorf("work: read project: %w", err)
	}
	if len(rows) == 0 {
		return projectInfo{}, apperr.NotFound("project not found")
	}
	return projectInfo{
		ID:          stringValue(rows[0]["id"]),
		OrgID:       stringValue(rows[0]["org_id"]),
		WorkspaceID: stringValue(rows[0]["workspace_id"]),
	}, nil
}

func loadProject(ctx context.Context, s *store.Store, orgID, projectID string) (projectInfo, error) {
	if strings.TrimSpace(projectID) == "" {
		return projectInfo{}, apperr.Invalid("project_id is required")
	}
	rows, err := queryRows(ctx, s,
		`SELECT record::id(id) AS id, org_id, workspace_id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return projectInfo{}, fmt.Errorf("work: read project: %w", err)
	}
	if len(rows) == 0 {
		return projectInfo{}, apperr.NotFound("project not found")
	}
	return projectInfo{
		ID:          stringValue(rows[0]["id"]),
		OrgID:       stringValue(rows[0]["org_id"]),
		WorkspaceID: stringValue(rows[0]["workspace_id"]),
	}, nil
}

// resolveWorkspace defaults a blank input workspace to the project workspace
// and rejects a nonblank value that does not match it.
func resolveWorkspace(project projectInfo, input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return project.WorkspaceID, nil
	}
	if value != project.WorkspaceID {
		return "", apperr.NotFound("workspace not found in project")
	}
	return value, nil
}

func validateLeaseTTL(ttl time.Duration) error {
	if ttl <= 0 {
		return apperr.Invalid("lease_ttl must be positive")
	}
	if ttl > maxLeaseTTL {
		return apperr.Invalid("lease_ttl must be at most 24h")
	}
	return nil
}

func validateEvidence(evidence []string) ([]string, []byte, error) {
	if len(evidence) == 0 {
		return nil, nil, apperr.Invalid("evidence must contain at least one item")
	}
	if len(evidence) > maxEvidenceItems {
		return nil, nil, apperr.Invalid(fmt.Sprintf("evidence must contain at most %d items", maxEvidenceItems))
	}
	cleaned := make([]string, 0, len(evidence))
	for i, raw := range evidence {
		redacted, _ := redact.String(raw)
		value, err := cleanRequired(fmt.Sprintf("evidence[%d]", i), redacted, maxEvidenceItemLength)
		if err != nil {
			return nil, nil, err
		}
		cleaned = append(cleaned, value)
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, nil, fmt.Errorf("work: encode evidence: %w", err)
	}
	return cleaned, encoded, nil
}

func encodeDefinition(def WorkflowDefinition) (string, error) {
	encoded, err := json.Marshal(def)
	if err != nil {
		return "", fmt.Errorf("work: encode workflow definition: %w", err)
	}
	return string(encoded), nil
}

func decodeDefinition(raw string) (WorkflowDefinition, error) {
	var def WorkflowDefinition
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		return WorkflowDefinition{}, fmt.Errorf("work: decode workflow definition: %w", err)
	}
	return def, nil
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

func queryRowsTx(ctx context.Context, tx *store.Tx, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := tx.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func queryRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := s.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		if float32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float64:
		if float64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func intValueOrError(row map[string]any, key string) (int, error) {
	v, ok := intValue(row[key])
	if !ok {
		return 0, fmt.Errorf("work: decode %s: unexpected %T", key, row[key])
	}
	return v, nil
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

func boolValue(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func decodeWorkflow(row map[string]any) (Workflow, error) {
	version, err := intValueOrError(row, "version")
	if err != nil {
		return Workflow{}, err
	}
	def, err := decodeDefinition(stringValue(row["definition_json"]))
	if err != nil {
		return Workflow{}, err
	}
	return Workflow{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
		ProjectID:   stringValue(row["project_id"]),
		Name:        stringValue(row["name"]),
		Version:     version,
		Definition:  def,
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeTaskState(row map[string]any) (Task, bool, error) {
	leaseActive, ok := boolValue(row["lease_active"])
	if !ok {
		return Task{}, false, fmt.Errorf("work: decode lease_active: unexpected %T", row["lease_active"])
	}
	workflowVersion, err := intValueOrError(row, "workflow_version")
	if err != nil {
		return Task{}, false, err
	}
	priority, err := intValueOrError(row, "priority")
	if err != nil {
		return Task{}, false, err
	}
	attempts, err := intValueOrError(row, "attempts")
	if err != nil {
		return Task{}, false, err
	}
	position, _ := intValue(row["position"])
	timeEstimate, _ := intValue(row["time_estimate_seconds"])
	sprintPoints, _ := intValue(row["sprint_points"])
	tags := []string{}
	if rawTags := optionalString(row, "tags_json"); rawTags != nil && strings.TrimSpace(*rawTags) != "" {
		if err := json.Unmarshal([]byte(*rawTags), &tags); err != nil {
			return Task{}, false, fmt.Errorf("work: decode tags_json: %w", err)
		}
	}
	if tags == nil {
		tags = []string{}
	}
	return Task{
		ID:                  stringValue(row["id"]),
		OrgID:               stringValue(row["org_id"]),
		WorkspaceID:         stringValue(row["workspace_id"]),
		ProjectID:           stringValue(row["project_id"]),
		WorkflowID:          stringValue(row["workflow_id"]),
		WorkflowVersion:     workflowVersion,
		Title:               stringValue(row["title"]),
		Description:         optionalString(row, "description"),
		Status:              stringValue(row["status"]),
		Priority:            priority,
		Position:            position,
		StartDate:           optionalString(row, "start_date"),
		TimeEstimateSeconds: timeEstimate,
		SprintPoints:        sprintPoints,
		Tags:                tags,
		ParentTaskID:        optionalString(row, "parent_task_id"),
		AssigneePrincipalID: optionalString(row, "assignee_principal_id"),
		DueAt:               optionalString(row, "due_at"),
		LeaseID:             optionalString(row, "lease_id"),
		LeaseOwner:          optionalString(row, "lease_owner_principal_id"),
		LeaseExpiresAt:      optionalString(row, "lease_expires_at"),
		Attempts:            attempts,
		CreatedBy:           stringValue(row["created_by"]),
		CreatedAt:           stringValue(row["created_at"]),
		UpdatedAt:           stringValue(row["updated_at"]),
	}, leaseActive, nil
}

func normalizeTaskAfterRow(row map[string]any) map[string]any {
	store.NormalizeRow(row)
	leaseActive := false
	leaseID := optionalString(row, "lease_id")
	expires := optionalString(row, "lease_expires_at")
	if leaseID != nil && *leaseID != "" && expires != nil && *expires != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, *expires); err == nil && parsed.After(time.Now().UTC()) {
			leaseActive = true
		}
	}
	row["lease_active"] = leaseActive
	return row
}

func decodeTask(row map[string]any) (Task, error) {
	task, _, err := decodeTaskState(row)
	return task, err
}

func decodeHandoff(row map[string]any) (Handoff, error) {
	var evidence []string
	if err := json.Unmarshal([]byte(stringValue(row["evidence_json"])), &evidence); err != nil {
		return Handoff{}, fmt.Errorf("work: decode handoff evidence: %w", err)
	}
	if evidence == nil {
		evidence = []string{}
	}
	return Handoff{
		ID:                stringValue(row["id"]),
		OrgID:             stringValue(row["org_id"]),
		WorkspaceID:       stringValue(row["workspace_id"]),
		ProjectID:         stringValue(row["project_id"]),
		TaskID:            stringValue(row["task_id"]),
		LeaseID:           stringValue(row["lease_id"]),
		AuthorPrincipalID: stringValue(row["author_principal_id"]),
		Outcome:           stringValue(row["outcome"]),
		Summary:           stringValue(row["summary"]),
		Evidence:          evidence,
		CreatedAt:         stringValue(row["created_at"]),
	}, nil
}

func decodeTimeEntry(row map[string]any) (TimeEntry, error) {
	duration, err := intValueOrError(row, "duration_seconds")
	if err != nil {
		return TimeEntry{}, err
	}
	return TimeEntry{
		ID:               stringValue(row["id"]),
		OrgID:            stringValue(row["org_id"]),
		WorkspaceID:      stringValue(row["workspace_id"]),
		ProjectID:        stringValue(row["project_id"]),
		TaskID:           optionalString(row, "task_id"),
		ActorPrincipalID: stringValue(row["actor_principal_id"]),
		ActorKind:        stringValue(row["actor_kind"]),
		Source:           stringValue(row["source"]),
		StartedAt:        stringValue(row["started_at"]),
		EndedAt:          optionalString(row, "ended_at"),
		DurationSeconds:  duration,
		Notes:            optionalString(row, "notes"),
		CreatedAt:        stringValue(row["created_at"]),
		UpdatedAt:        stringValue(row["updated_at"]),
	}, nil
}
