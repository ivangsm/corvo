package instructions

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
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
	maxTxAttempts = 8

	maxTitleLength = 500
	maxBodyLength  = 20000

	prefixInstructionRevision = "irev"
	prefixInstructionAck      = "iack"

	instructionProjection = `record::id(id) AS id, org_id, workspace_id, project_id, scope,
		title, body, priority, status, version,
		IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at,
		created_by, type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

	ackProjection = `record::id(id) AS id, org_id, instruction_id, principal_id, version,
		type::string(acknowledged_at) AS acknowledged_at`
)

// Service implements prioritized instructions over a Store and events.Writer.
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
		return errors.New("instructions: store is not configured")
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
			return fmt.Errorf("instructions: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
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

func requireOrgRead(actor events.Actor, orgID string) error {
	if strings.TrimSpace(orgID) == "" {
		return apperr.Invalid("org_id is required")
	}
	if actor.OrgID == "" || actor.OrgID != orgID {
		return apperr.Forbidden("actor is not allowed to access this organization")
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func hasDisallowedTextControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) >= 0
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

// cleanBody validates body text while preserving it verbatim. Newlines, tabs,
// and carriage returns are allowed; other control characters are rejected.
func cleanBody(field, raw string, maxLen int) (string, error) {
	if hasDisallowedTextControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	if strings.TrimSpace(raw) == "" {
		return "", apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	if utf8.RuneCountInString(raw) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return raw, nil
}

func parsePriority(raw string, defaultNormal bool) (Priority, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" && defaultNormal {
		return PriorityNormal, nil
	}
	switch Priority(value) {
	case PriorityCritical, PriorityHigh, PriorityNormal, PriorityLow:
		return Priority(value), nil
	default:
		return "", apperr.Invalid("priority must be one of critical, high, normal, low")
	}
}

func parseScope(raw Scope) (Scope, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	switch Scope(value) {
	case ScopeOrg, ScopeWorkspace, ScopeProject:
		return Scope(value), nil
	default:
		return "", apperr.Invalid("scope must be one of org, workspace, project")
	}
}

func parseStatus(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "active", "archived":
		return value, nil
	default:
		return "", apperr.Invalid("status must be one of active, archived")
	}
}

func priorityRank(p Priority) int {
	switch p {
	case PriorityCritical:
		return 0
	case PriorityHigh:
		return 1
	case PriorityNormal:
		return 2
	case PriorityLow:
		return 3
	default:
		return 4
	}
}

func scopeSpecificity(s Scope) int {
	switch s {
	case ScopeProject:
		return 0
	case ScopeWorkspace:
		return 1
	case ScopeOrg:
		return 2
	default:
		return 3
	}
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("instructions: generate %s id: %w", prefix, err)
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

func queryRowsTx(ctx context.Context, tx *store.Tx, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := tx.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func queryRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := s.Query(ctx, query, vars)
	return decodeRows(res, err)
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

func optionalString(row map[string]any, key string) *string {
	v, ok := row[key]
	if !ok || v == nil {
		return nil
	}
	s := stringValue(v)
	return &s
}

func decodeInstruction(row map[string]any) (Instruction, error) {
	version, ok := intValue(row["version"])
	if !ok {
		return Instruction{}, fmt.Errorf("instructions: decode instruction version: unexpected %T", row["version"])
	}
	return Instruction{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: optionalString(row, "workspace_id"),
		ProjectID:   optionalString(row, "project_id"),
		Scope:       Scope(stringValue(row["scope"])),
		Title:       stringValue(row["title"]),
		Body:        stringValue(row["body"]),
		Priority:    Priority(stringValue(row["priority"])),
		Status:      stringValue(row["status"]),
		Version:     version,
		ExpiresAt:   optionalString(row, "expires_at"),
		CreatedBy:   stringValue(row["created_by"]),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeAck(row map[string]any) Acknowledgement {
	version, ok := intValue(row["version"])
	if !ok {
		version = 1
	}
	return Acknowledgement{
		ID:             stringValue(row["id"]),
		OrgID:          stringValue(row["org_id"]),
		InstructionID:  stringValue(row["instruction_id"]),
		PrincipalID:    stringValue(row["principal_id"]),
		Version:        version,
		AcknowledgedAt: stringValue(row["acknowledged_at"]),
	}
}

// resolveInstructionScopeTx verifies that the organization and the
// scope-selected workspace/project exist in orgID and returns the normalized
// workspace_id and project_id values to persist.
func resolveInstructionScopeTx(ctx context.Context, tx *store.Tx, orgID string, scope Scope, workspaceID, projectID string) (*string, *string, error) {
	ws := strings.TrimSpace(workspaceID)
	project := strings.TrimSpace(projectID)

	orgRows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM organization WHERE id = type::record('organization', $org_id) LIMIT 1;`,
		map[string]any{"org_id": orgID})
	if err != nil {
		return nil, nil, fmt.Errorf("instructions: read organization: %w", err)
	}
	if len(orgRows) == 0 {
		return nil, nil, apperr.NotFound("organization not found")
	}

	switch scope {
	case ScopeOrg:
		if ws != "" {
			return nil, nil, apperr.Invalid("workspace_id must be empty for org scope")
		}
		if project != "" {
			return nil, nil, apperr.Invalid("project_id must be empty for org scope")
		}
		return nil, nil, nil
	case ScopeWorkspace:
		if ws == "" {
			return nil, nil, apperr.Invalid("workspace_id is required for workspace scope")
		}
		if project != "" {
			return nil, nil, apperr.Invalid("project_id must be empty for workspace scope")
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id FROM workspace WHERE id = type::record('workspace', $workspace_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"workspace_id": ws, "org_id": orgID})
		if err != nil {
			return nil, nil, fmt.Errorf("instructions: read workspace: %w", err)
		}
		if len(rows) == 0 {
			return nil, nil, apperr.NotFound("workspace not found")
		}
		return &ws, nil, nil
	case ScopeProject:
		if project == "" {
			return nil, nil, apperr.Invalid("project_id is required for project scope")
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id, workspace_id FROM project WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"project_id": project, "org_id": orgID})
		if err != nil {
			return nil, nil, fmt.Errorf("instructions: read project: %w", err)
		}
		if len(rows) == 0 {
			return nil, nil, apperr.NotFound("project not found")
		}
		projectWS := stringValue(rows[0]["workspace_id"])
		if ws != "" && ws != projectWS {
			return nil, nil, apperr.NotFound("workspace not found in project")
		}
		if ws == "" {
			ws = projectWS
		}
		return &ws, &project, nil
	default:
		return nil, nil, apperr.Invalid("scope must be one of org, workspace, project")
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// CreateInstruction creates an active version-1 instruction and its initial
// immutable revision snapshot. Blank priority defaults to normal.
func (s *Service) CreateInstruction(ctx context.Context, actor events.Actor, meta events.Meta, in CreateInstructionInput) (Instruction, error) {
	if err := requireAdminActor(actor, in.OrgID); err != nil {
		return Instruction{}, err
	}
	scope, err := parseScope(in.Scope)
	if err != nil {
		return Instruction{}, err
	}
	redactedTitle, _ := redact.String(in.Title)
	title, err := cleanRequired("title", redactedTitle, maxTitleLength)
	if err != nil {
		return Instruction{}, err
	}
	redactedBody, _ := redact.String(in.Body)
	body, err := cleanBody("body", redactedBody, maxBodyLength)
	if err != nil {
		return Instruction{}, err
	}
	priority, err := parsePriority(string(in.Priority), true)
	if err != nil {
		return Instruction{}, err
	}
	hasExpires := in.ExpiresAt != nil
	var expiresValue time.Time
	if hasExpires {
		expiresValue = in.ExpiresAt.UTC()
	}

	var result Instruction
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		ws, project, err := resolveInstructionScopeTx(ctx, tx, in.OrgID, scope, in.WorkspaceID, in.ProjectID)
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(ws), derefString(project), true) {
			return apperr.Forbidden("token scope does not permit creating instructions for this scope")
		}
		instructionID, err := newID(id.PrefixInstruction)
		if err != nil {
			return err
		}
		revisionID, err := newID(prefixInstructionRevision)
		if err != nil {
			return err
		}

		if err := tx.Exec(ctx,
			`CREATE instruction SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				scope = $scope,
				title = $title,
				body = $body,
				priority = $priority,
				status = 'active',
				version = 1,
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END,
				created_by = $created_by;`,
			map[string]any{
				"id":           instructionID,
				"org_id":       in.OrgID,
				"workspace_id": derefString(ws),
				"project_id":   derefString(project),
				"scope":        string(scope),
				"title":        title,
				"body":         body,
				"priority":     string(priority),
				"has_expires":  hasExpires,
				"expires_at":   expiresValue,
				"created_by":   actor.PrincipalID,
			}); err != nil {
			return fmt.Errorf("instructions: create instruction: %w", err)
		}

		if err := tx.Exec(ctx,
			`CREATE instruction_revision SET
				id = $id,
				instruction_id = $instruction_id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				title = $title,
				body = $body,
				priority = $priority,
				status = 'active',
				created_by = $created_by,
				version = 1,
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END;`,
			map[string]any{
				"id":             revisionID,
				"instruction_id": instructionID,
				"org_id":         in.OrgID,
				"workspace_id":   derefString(ws),
				"project_id":     derefString(project),
				"title":          title,
				"body":           body,
				"priority":       string(priority),
				"created_by":     actor.PrincipalID,
				"has_expires":    hasExpires,
				"expires_at":     expiresValue,
			}); err != nil {
			return fmt.Errorf("instructions: create instruction revision: %w", err)
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+instructionProjection+` FROM instruction WHERE id = type::record('instruction', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": instructionID, "org_id": in.OrgID})
		if err != nil {
			return fmt.Errorf("instructions: read instruction: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("instructions: instruction %s not found after create", instructionID)
		}
		created, err := decodeInstruction(rows[0])
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id": in.OrgID,
			"instruction_id":  instructionID,
			"revision_id":     revisionID,
			"scope":           string(scope),
			"priority":        string(priority),
			"status":          "active",
			"version":         1,
			"title":           title,
		}
		payload := map[string]any{
			"organization_id": in.OrgID,
			"instruction_id":  instructionID,
			"scope":           string(scope),
			"priority":        string(priority),
			"status":          "active",
			"version":         1,
		}
		if created.WorkspaceID != nil {
			metadata["workspace_id"] = *created.WorkspaceID
			payload["workspace_id"] = *created.WorkspaceID
		}
		if created.ProjectID != nil {
			metadata["project_id"] = *created.ProjectID
			payload["project_id"] = *created.ProjectID
		}
		if created.ExpiresAt != nil {
			metadata["expires_at"] = *created.ExpiresAt
			payload["expires_at"] = *created.ExpiresAt
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      derefString(created.WorkspaceID),
			ProjectID:        derefString(created.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "instruction.create",
			ResourceType:     "instruction",
			ResourceID:       instructionID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "instruction.created",
				EntityType: "instruction",
				EntityID:   instructionID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}

		result = created
		return nil
	})
	if err != nil {
		return Instruction{}, err
	}
	return result, nil
}

// UpdateInstruction replaces title, body, priority, and (when nonblank) status,
// incrementing version and writing an immutable instruction_revision snapshot.
// expectedVersion must equal the current version or apperr.StaleRevision is
// returned with the current version in Details. A blank status keeps the current
// status. A nil expiresAt keeps the existing expiry; a non-nil value replaces it.
func (s *Service) UpdateInstruction(ctx context.Context, actor events.Actor, meta events.Meta, orgID, instructionID string, expectedVersion int, title, body, priority, status string, expiresAt *time.Time) (Instruction, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Instruction{}, err
	}
	instructionID = strings.TrimSpace(instructionID)
	if instructionID == "" {
		return Instruction{}, apperr.Invalid("instruction_id is required")
	}
	redactedTitle, _ := redact.String(title)
	cleanTitle, err := cleanRequired("title", redactedTitle, maxTitleLength)
	if err != nil {
		return Instruction{}, err
	}
	redactedBody, _ := redact.String(body)
	cleanBodyValue, err := cleanBody("body", redactedBody, maxBodyLength)
	if err != nil {
		return Instruction{}, err
	}
	cleanPriority, err := parsePriority(priority, false)
	if err != nil {
		return Instruction{}, err
	}
	keepStatus := strings.TrimSpace(status) == ""
	cleanStatus := ""
	if !keepStatus {
		cleanStatus, err = parseStatus(status)
		if err != nil {
			return Instruction{}, err
		}
	}
	replaceExpires := expiresAt != nil
	var expiresValue time.Time
	if replaceExpires {
		expiresValue = expiresAt.UTC()
	}

	var result Instruction
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+instructionProjection+` FROM instruction WHERE id = type::record('instruction', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": instructionID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("instructions: read instruction: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("instruction not found")
		}
		current, err := decodeInstruction(rows[0])
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(current.WorkspaceID), derefString(current.ProjectID), true) {
			return apperr.Forbidden("token scope does not permit updating this instruction")
		}
		if current.Version != expectedVersion {
			return apperr.StaleRevision(fmt.Sprintf(
				"instruction %s version is stale: expected %d, current %d",
				instructionID, expectedVersion, current.Version)).WithDetails(map[string]any{
				"instruction_id":   instructionID,
				"expected_version": expectedVersion,
				"current_version":  current.Version,
			})
		}

		nextVersion := current.Version + 1
		nextStatus := current.Status
		if !keepStatus {
			nextStatus = cleanStatus
		}

		if replaceExpires {
			if err := tx.Exec(ctx,
				`UPDATE instruction SET
					title = $title,
					body = $body,
					priority = $priority,
					status = $status,
					version = $version,
					expires_at = $expires_at,
					updated_at = time::now()
				WHERE id = type::record('instruction', $id) AND org_id = $org_id;`,
				map[string]any{
					"id":         instructionID,
					"org_id":     orgID,
					"title":      cleanTitle,
					"body":       cleanBodyValue,
					"priority":   string(cleanPriority),
					"status":     nextStatus,
					"version":    nextVersion,
					"expires_at": expiresValue,
				}); err != nil {
				return fmt.Errorf("instructions: update instruction: %w", err)
			}
		} else {
			if err := tx.Exec(ctx,
				`UPDATE instruction SET
					title = $title,
					body = $body,
					priority = $priority,
					status = $status,
					version = $version,
					updated_at = time::now()
				WHERE id = type::record('instruction', $id) AND org_id = $org_id;`,
				map[string]any{
					"id":       instructionID,
					"org_id":   orgID,
					"title":    cleanTitle,
					"body":     cleanBodyValue,
					"priority": string(cleanPriority),
					"status":   nextStatus,
					"version":  nextVersion,
				}); err != nil {
				return fmt.Errorf("instructions: update instruction: %w", err)
			}
		}

		revisionID, err := newID(prefixInstructionRevision)
		if err != nil {
			return err
		}
		effectiveExpires := expiresValue
		hasEffectiveExpires := replaceExpires
		if !replaceExpires && current.ExpiresAt != nil {
			parsed, err := time.Parse(time.RFC3339Nano, *current.ExpiresAt)
			if err != nil {
				return fmt.Errorf("instructions: decode current expires_at: %w", err)
			}
			effectiveExpires = parsed.UTC()
			hasEffectiveExpires = true
		}
		if err := tx.Exec(ctx,
			`CREATE instruction_revision SET
				id = $id,
				instruction_id = $instruction_id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				title = $title,
				body = $body,
				priority = $priority,
				status = $status,
				created_by = $created_by,
				version = $version,
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END;`,
			map[string]any{
				"id":             revisionID,
				"instruction_id": instructionID,
				"org_id":         orgID,
				"workspace_id":   derefString(current.WorkspaceID),
				"project_id":     derefString(current.ProjectID),
				"title":          cleanTitle,
				"body":           cleanBodyValue,
				"priority":       string(cleanPriority),
				"status":         nextStatus,
				"created_by":     actor.PrincipalID,
				"version":        nextVersion,
				"has_expires":    hasEffectiveExpires,
				"expires_at":     effectiveExpires,
			}); err != nil {
			return fmt.Errorf("instructions: create instruction revision: %w", err)
		}

		updatedRows, err := queryRowsTx(ctx, tx,
			`SELECT `+instructionProjection+` FROM instruction WHERE id = type::record('instruction', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": instructionID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("instructions: read updated instruction: %w", err)
		}
		if len(updatedRows) != 1 {
			return fmt.Errorf("instructions: instruction %s not found after update", instructionID)
		}
		updated, err := decodeInstruction(updatedRows[0])
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":  orgID,
			"instruction_id":   instructionID,
			"revision_id":      revisionID,
			"scope":            string(updated.Scope),
			"priority":         string(updated.Priority),
			"status":           updated.Status,
			"version":          updated.Version,
			"previous_version": current.Version,
			"title":            updated.Title,
		}
		payload := map[string]any{
			"organization_id":  orgID,
			"instruction_id":   instructionID,
			"scope":            string(updated.Scope),
			"priority":         string(updated.Priority),
			"status":           updated.Status,
			"version":          updated.Version,
			"previous_version": current.Version,
		}
		if updated.WorkspaceID != nil {
			metadata["workspace_id"] = *updated.WorkspaceID
			payload["workspace_id"] = *updated.WorkspaceID
		}
		if updated.ProjectID != nil {
			metadata["project_id"] = *updated.ProjectID
			payload["project_id"] = *updated.ProjectID
		}
		if updated.ExpiresAt != nil {
			metadata["expires_at"] = *updated.ExpiresAt
			payload["expires_at"] = *updated.ExpiresAt
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      derefString(updated.WorkspaceID),
			ProjectID:        derefString(updated.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "instruction.update",
			ResourceType:     "instruction",
			ResourceID:       instructionID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "instruction.updated",
				EntityType: "instruction",
				EntityID:   instructionID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}

		result = updated
		return nil
	})
	if err != nil {
		return Instruction{}, err
	}
	return result, nil
}

// ListEffective returns applicable active, unexpired instructions for the org
// and optional workspace/project. Org-scoped instructions always apply;
// workspace- and project-scoped instructions apply only when the matching
// identifier is supplied. Results are ordered by priority (critical, high,
// normal, low), then scope specificity (project, workspace, org), then newer
// version, then instruction ID. PrecedenceRank is 1-based over that order. The
// returned slice is never nil.
func (s *Service) ListEffective(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]EffectiveInstruction, error) {
	if err := requireOrgRead(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, errors.New("instructions: store is not configured")
	}
	ws := strings.TrimSpace(workspaceID)
	project := strings.TrimSpace(projectID)

	if project != "" {
		rows, err := queryRows(ctx, s.s,
			`SELECT record::id(id) AS id, workspace_id FROM project WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"project_id": project, "org_id": orgID})
		if err != nil {
			return nil, fmt.Errorf("instructions: read project: %w", err)
		}
		if len(rows) == 0 {
			return nil, apperr.NotFound("project not found")
		}
		if ws != "" && ws != stringValue(rows[0]["workspace_id"]) {
			return nil, apperr.NotFound("workspace not found in project")
		}
	} else if ws != "" {
		rows, err := queryRows(ctx, s.s,
			`SELECT record::id(id) AS id FROM workspace WHERE id = type::record('workspace', $workspace_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"workspace_id": ws, "org_id": orgID})
		if err != nil {
			return nil, fmt.Errorf("instructions: read workspace: %w", err)
		}
		if len(rows) == 0 {
			return nil, apperr.NotFound("workspace not found")
		}
	}

	rows, err := queryRows(ctx, s.s,
		`SELECT `+instructionProjection+` FROM instruction
		WHERE org_id = $org_id
			AND status = 'active'
			AND (expires_at = NONE OR expires_at > time::now())
			AND (
				scope = 'org'
				OR (scope = 'workspace' AND $workspace_id != '' AND workspace_id = $workspace_id)
				OR (scope = 'project' AND $project_id != '' AND project_id = $project_id)
			);`,
		map[string]any{"org_id": orgID, "workspace_id": ws, "project_id": project})
	if err != nil {
		return nil, fmt.Errorf("instructions: list effective instructions: %w", err)
	}
	items := make([]Instruction, 0, len(rows))
	for _, row := range rows {
		instr, err := decodeInstruction(row)
		if err != nil {
			return nil, err
		}
		items = append(items, instr)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := priorityRank(a.Priority), priorityRank(b.Priority); ra != rb {
			return ra < rb
		}
		if sa, sb := scopeSpecificity(a.Scope), scopeSpecificity(b.Scope); sa != sb {
			return sa < sb
		}
		if a.Version != b.Version {
			return a.Version > b.Version
		}
		return a.ID < b.ID
	})

	result := make([]EffectiveInstruction, 0, len(items))
	for i, instr := range items {
		result = append(result, EffectiveInstruction{
			Instruction:    instr,
			PrecedenceRank: i + 1,
			Reason:         fmt.Sprintf("priority=%s; scope=%s", instr.Priority, instr.Scope),
		})
	}
	return result, nil
}

// Acknowledge records that actor acknowledged the current version of
// instructionID. Archived or expired instructions are rejected with
// apperr.Conflict. Acknowledgements are idempotent per (instruction, principal,
// version): acknowledging the same version again returns the existing row
// without writing another audit/outbox event, while a new instruction version
// creates a new acknowledgement row and preserves the prior version history.
func (s *Service) Acknowledge(ctx context.Context, actor events.Actor, meta events.Meta, orgID, instructionID string) (Acknowledgement, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Acknowledgement{}, err
	}
	instructionID = strings.TrimSpace(instructionID)
	if instructionID == "" {
		return Acknowledgement{}, apperr.Invalid("instruction_id is required")
	}

	var result Acknowledgement
	err := s.withTx(ctx, orgID, func(tx *store.Tx) error {
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+instructionProjection+` FROM instruction WHERE id = type::record('instruction', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": instructionID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("instructions: read instruction: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("instruction not found")
		}
		instr, err := decodeInstruction(rows[0])
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(instr.WorkspaceID), derefString(instr.ProjectID), true) {
			return apperr.Forbidden("token scope does not permit acknowledging this instruction")
		}
		if instr.Status != "active" {
			return apperr.Conflict("instruction is archived and cannot be acknowledged")
		}
		if instr.ExpiresAt != nil {
			expiresAt, err := time.Parse(time.RFC3339Nano, *instr.ExpiresAt)
			if err != nil {
				return fmt.Errorf("instructions: decode instruction expires_at: %w", err)
			}
			if !time.Now().UTC().Before(expiresAt.UTC()) {
				return apperr.Conflict("instruction has expired and cannot be acknowledged")
			}
		}

		existingRows, err := queryRowsTx(ctx, tx,
			`SELECT `+ackProjection+` FROM instruction_ack
			WHERE org_id = $org_id AND instruction_id = $instruction_id AND principal_id = $principal_id
				AND version = $version LIMIT 1;`,
			map[string]any{
				"org_id":         orgID,
				"instruction_id": instructionID,
				"principal_id":   actor.PrincipalID,
				"version":        instr.Version,
			})
		if err != nil {
			return fmt.Errorf("instructions: read acknowledgement: %w", err)
		}
		if len(existingRows) > 0 {
			result = decodeAck(existingRows[0])
			return nil
		}

		ackID, err := newID(prefixInstructionAck)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE instruction_ack SET
				id = $id,
				org_id = $org_id,
				instruction_id = $instruction_id,
				principal_id = $principal_id,
				version = $version,
				acknowledged_at = time::now();`,
			map[string]any{
				"id":             ackID,
				"org_id":         orgID,
				"instruction_id": instructionID,
				"principal_id":   actor.PrincipalID,
				"version":        instr.Version,
			}); err != nil {
			return fmt.Errorf("instructions: create acknowledgement: %w", err)
		}
		ackRows, err := queryRowsTx(ctx, tx,
			`SELECT `+ackProjection+` FROM instruction_ack WHERE id = type::record('instruction_ack', $id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"id": ackID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("instructions: read created acknowledgement: %w", err)
		}
		if len(ackRows) != 1 {
			return fmt.Errorf("instructions: acknowledgement %s not found after create", ackID)
		}
		ack := decodeAck(ackRows[0])

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      derefString(instr.WorkspaceID),
			ProjectID:        derefString(instr.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "instruction.acknowledge",
			ResourceType:     "instruction",
			ResourceID:       instructionID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id": orgID,
				"instruction_id":  instructionID,
				"ack_id":          ack.ID,
				"principal_id":    actor.PrincipalID,
				"version":         instr.Version,
				"acknowledged_at": ack.AcknowledgedAt,
			},
			Outbox: &events.OutboxInput{
				EventType:  "instruction.acknowledged",
				EntityType: "instruction",
				EntityID:   instructionID,
				Payload: map[string]any{
					"organization_id": orgID,
					"instruction_id":  instructionID,
					"ack_id":          ack.ID,
					"principal_id":    actor.PrincipalID,
					"version":         instr.Version,
					"acknowledged_at": ack.AcknowledgedAt,
				},
			},
		}); err != nil {
			return err
		}

		result = ack
		return nil
	})
	if err != nil {
		return Acknowledgement{}, err
	}
	return result, nil
}
