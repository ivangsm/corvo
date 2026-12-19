package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts = 8

	maxShortFieldLength    = 512
	maxNameFieldLength     = 500
	maxPolicyFloorLength   = 200
	maxResolutionReasonLen = 5000
	maxReviewNotesLen      = 5000
	maxContenders          = 32

	defaultListLimit = 200
	maxListLimit     = 200

	conflictProjection = `record::id(id) AS id, org_id, workspace_id, project_id, kind, scope,
		contenders_json, requester_principal_id, requester_kind, automated, state,
		policy_floor_applied, resolution_actor_principal_id, resolution_reason,
		IF resolved_at = NONE THEN NONE ELSE type::string(resolved_at) END AS resolved_at,
		IF deadline = NONE THEN NONE ELSE type::string(deadline) END AS deadline,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

	confirmationProjection = `record::id(id) AS id, org_id, workspace_id, project_id,
		action_type, action_digest, target_type, target_id, target_version,
		requester_principal_id, requester_kind, execution_mode, mode_source, state,
		requires_blocking, approver_principal_id,
		IF decided_at = NONE THEN NONE ELSE type::string(decided_at) END AS decided_at,
		IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at,
		review_state, review_actor_principal_id, review_notes,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
)

// Service implements governance records over a Store and events.Writer.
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
		return errors.New("governance: store is not configured")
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
			return fmt.Errorf("governance: wait to retry transaction: %w", err)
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

func requireAdminHumanActor(actor events.Actor, orgID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if !events.IsAdminActor(actor) {
		return apperr.Forbidden("administrative human role (owner or admin) is required")
	}
	return nil
}

func samePrincipalID(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func requireMatchingActor(actor events.Actor, claimedID, field string) error {
	claimed := strings.TrimSpace(claimedID)
	if !samePrincipalID(claimed, actor.PrincipalID) {
		return apperr.Forbidden(field + " must match the authenticated actor")
	}
	return nil
}

func validateRequesterPrincipalTx(ctx context.Context, tx *store.Tx, orgID, principalID string) error {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM principal WHERE id = type::record('principal', $principal_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"principal_id": principalID, "org_id": orgID})
	if err != nil {
		return fmt.Errorf("governance: read requester principal: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("requester principal not found")
	}
	return nil
}

func deriveExecutionModeTx(ctx context.Context, tx *store.Tx, orgID string, actor events.Actor) (agentmeta.ExecutionMode, string, error) {
	switch strings.ToLower(strings.TrimSpace(actor.Kind)) {
	case "human":
		return agentmeta.ModeInteractive, "verified", nil
	case "agent":
		rows, err := queryRowsTx(ctx, tx,
			`SELECT execution_mode FROM agent_profile
				WHERE principal_id = $principal_id AND org_id = $org_id LIMIT 1;`,
			map[string]any{"principal_id": actor.PrincipalID, "org_id": orgID})
		if err != nil {
			return "", "", fmt.Errorf("governance: read agent profile: %w", err)
		}
		if len(rows) == 0 {
			return agentmeta.ModeUnknown, "declared", nil
		}
		rawMode := strings.TrimSpace(stringValue(rows[0]["execution_mode"]))
		if rawMode == "" {
			return agentmeta.ModeUnknown, "declared", nil
		}
		return agentmeta.NormalizeExecutionMode(rawMode), "verified", nil
	default:
		return agentmeta.ModeUnknown, "declared", nil
	}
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

// cleanOptionalText validates optional free text, allowing newlines, tabs, and
// carriage returns while rejecting other control characters.
func cleanOptionalText(field, raw string, maxLen int) (string, error) {
	if hasDisallowedTextControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	if utf8.RuneCountInString(raw) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return raw, nil
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("governance: generate %s id: %w", prefix, err)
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

func boolValue(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func optionalString(row map[string]any, key string) *string {
	v, ok := row[key]
	if !ok || v == nil {
		return nil
	}
	s := stringValue(v)
	return &s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func orgExistsTx(ctx context.Context, tx *store.Tx, orgID string) (bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM organization WHERE id = type::record('organization', $org_id) LIMIT 1;`,
		map[string]any{"org_id": orgID})
	if err != nil {
		return false, fmt.Errorf("governance: read organization: %w", err)
	}
	return len(rows) > 0, nil
}

func workspaceExistsTx(ctx context.Context, tx *store.Tx, orgID, workspaceID string) (bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM workspace WHERE id = type::record('workspace', $workspace_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"workspace_id": workspaceID, "org_id": orgID})
	if err != nil {
		return false, fmt.Errorf("governance: read workspace: %w", err)
	}
	return len(rows) > 0, nil
}

func projectWorkspaceTx(ctx context.Context, tx *store.Tx, orgID, projectID string) (string, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id, workspace_id FROM project WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return "", false, fmt.Errorf("governance: read project: %w", err)
	}
	if len(rows) == 0 {
		return "", false, nil
	}
	return stringValue(rows[0]["workspace_id"]), true, nil
}

// resolveConflictScopeTx validates conflict scope/workspace/project consistency
// and tenant ownership, returning normalized optional identifiers.
func resolveConflictScopeTx(ctx context.Context, tx *store.Tx, orgID, scope, workspaceID, projectID string) (*string, *string, error) {
	ws := strings.TrimSpace(workspaceID)
	project := strings.TrimSpace(projectID)

	exists, err := orgExistsTx(ctx, tx, orgID)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, apperr.NotFound("organization not found")
	}

	switch scope {
	case "org":
		if ws != "" {
			return nil, nil, apperr.Invalid("workspace_id must be empty for org scope")
		}
		if project != "" {
			return nil, nil, apperr.Invalid("project_id must be empty for org scope")
		}
		return nil, nil, nil
	case "workspace":
		if ws == "" {
			return nil, nil, apperr.Invalid("workspace_id is required for workspace scope")
		}
		if project != "" {
			return nil, nil, apperr.Invalid("project_id must be empty for workspace scope")
		}
		ok, err := workspaceExistsTx(ctx, tx, orgID, ws)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, apperr.NotFound("workspace not found")
		}
		return &ws, nil, nil
	case "project":
		if project == "" {
			return nil, nil, apperr.Invalid("project_id is required for project scope")
		}
		projectWS, ok, err := projectWorkspaceTx(ctx, tx, orgID, project)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, apperr.NotFound("project not found")
		}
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

// resolveOptionalScopeTx validates optional workspace/project ownership for
// confirmation records. A project implies its workspace; a blank workspace with
// no project is allowed for org-level actions.
func resolveOptionalScopeTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID string) (*string, *string, error) {
	ws := strings.TrimSpace(workspaceID)
	project := strings.TrimSpace(projectID)

	if project != "" {
		projectWS, ok, err := projectWorkspaceTx(ctx, tx, orgID, project)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, apperr.NotFound("project not found")
		}
		if ws != "" && ws != projectWS {
			return nil, nil, apperr.NotFound("workspace not found in project")
		}
		ws = projectWS
		return &ws, &project, nil
	}
	if ws != "" {
		ok, err := workspaceExistsTx(ctx, tx, orgID, ws)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, apperr.NotFound("workspace not found")
		}
		return &ws, nil, nil
	}
	exists, err := orgExistsTx(ctx, tx, orgID)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, apperr.NotFound("organization not found")
	}
	return nil, nil, nil
}

func parseConflictKind(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "memory", "instruction", "feedback", "policy":
		return value, nil
	default:
		return "", apperr.Invalid("kind must be one of memory, instruction, feedback, policy")
	}
}

func parseConflictScope(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "org", "workspace", "project":
		return value, nil
	default:
		return "", apperr.Invalid("scope must be one of org, workspace, project")
	}
}

func parseConflictState(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "resolved_by_user", "auto_resolved_requester", "expired_blocked":
		return value, nil
	default:
		return "", apperr.Invalid("state must be one of resolved_by_user, auto_resolved_requester, expired_blocked")
	}
}

func parseModeSource(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "declared", nil
	}
	switch value {
	case "declared", "verified":
		return value, nil
	default:
		return "", apperr.Invalid("mode_source must be one of declared, verified")
	}
}

func decodeConflict(row map[string]any) (ConflictRecord, error) {
	contendersJSON := stringValue(row["contenders_json"])
	var contenders []ConflictContender
	if err := json.Unmarshal([]byte(contendersJSON), &contenders); err != nil {
		return ConflictRecord{}, fmt.Errorf("governance: decode conflict contenders: %w", err)
	}
	if contenders == nil {
		contenders = make([]ConflictContender, 0)
	}
	automated, ok := boolValue(row["automated"])
	if !ok {
		return ConflictRecord{}, fmt.Errorf("governance: decode conflict automated: unexpected %T", row["automated"])
	}
	return ConflictRecord{
		ID:                         stringValue(row["id"]),
		OrgID:                      stringValue(row["org_id"]),
		WorkspaceID:                optionalString(row, "workspace_id"),
		ProjectID:                  optionalString(row, "project_id"),
		Kind:                       stringValue(row["kind"]),
		Scope:                      stringValue(row["scope"]),
		Contenders:                 contenders,
		RequesterPrincipalID:       stringValue(row["requester_principal_id"]),
		RequesterKind:              stringValue(row["requester_kind"]),
		Automated:                  automated,
		State:                      stringValue(row["state"]),
		PolicyFloorApplied:         stringValue(row["policy_floor_applied"]),
		ResolutionActorPrincipalID: optionalString(row, "resolution_actor_principal_id"),
		ResolutionReason:           optionalString(row, "resolution_reason"),
		ResolvedAt:                 optionalString(row, "resolved_at"),
		Deadline:                   optionalString(row, "deadline"),
		CreatedAt:                  stringValue(row["created_at"]),
		UpdatedAt:                  stringValue(row["updated_at"]),
	}, nil
}

func decodeConfirmation(row map[string]any) (ConfirmationRecord, error) {
	requiresBlocking, ok := boolValue(row["requires_blocking"])
	if !ok {
		return ConfirmationRecord{}, fmt.Errorf("governance: decode confirmation requires_blocking: unexpected %T", row["requires_blocking"])
	}
	return ConfirmationRecord{
		ID:                     stringValue(row["id"]),
		OrgID:                  stringValue(row["org_id"]),
		WorkspaceID:            optionalString(row, "workspace_id"),
		ProjectID:              optionalString(row, "project_id"),
		ActionType:             stringValue(row["action_type"]),
		ActionDigest:           stringValue(row["action_digest"]),
		TargetType:             stringValue(row["target_type"]),
		TargetID:               stringValue(row["target_id"]),
		TargetVersion:          stringValue(row["target_version"]),
		RequesterPrincipalID:   stringValue(row["requester_principal_id"]),
		RequesterKind:          stringValue(row["requester_kind"]),
		ExecutionMode:          stringValue(row["execution_mode"]),
		ModeSource:             stringValue(row["mode_source"]),
		State:                  stringValue(row["state"]),
		RequiresBlocking:       requiresBlocking,
		ApproverPrincipalID:    optionalString(row, "approver_principal_id"),
		DecidedAt:              optionalString(row, "decided_at"),
		ExpiresAt:              optionalString(row, "expires_at"),
		ReviewState:            optionalString(row, "review_state"),
		ReviewActorPrincipalID: optionalString(row, "review_actor_principal_id"),
		ReviewNotes:            optionalString(row, "review_notes"),
		CreatedAt:              stringValue(row["created_at"]),
		UpdatedAt:              stringValue(row["updated_at"]),
	}, nil
}

func loadConflictTx(ctx context.Context, tx *store.Tx, orgID, conflictID string) (ConflictRecord, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+conflictProjection+` FROM conflict_record WHERE id = type::record('conflict_record', $id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"id": conflictID, "org_id": orgID})
	if err != nil {
		return ConflictRecord{}, fmt.Errorf("governance: read conflict: %w", err)
	}
	if len(rows) == 0 {
		return ConflictRecord{}, apperr.NotFound("conflict not found")
	}
	return decodeConflict(rows[0])
}

func loadConfirmationTx(ctx context.Context, tx *store.Tx, orgID, confirmationID string) (ConfirmationRecord, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+confirmationProjection+` FROM confirmation_record WHERE id = type::record('confirmation_record', $id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"id": confirmationID, "org_id": orgID})
	if err != nil {
		return ConfirmationRecord{}, fmt.Errorf("governance: read confirmation: %w", err)
	}
	if len(rows) == 0 {
		return ConfirmationRecord{}, apperr.NotFound("confirmation not found")
	}
	return decodeConfirmation(rows[0])
}

// OpenConflict opens a durable conflict record in state "open". Contenders must
// be non-empty and each contender requires source, scope, and author.
func (s *Service) OpenConflict(ctx context.Context, actor events.Actor, meta events.Meta, in OpenConflictInput) (ConflictRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return ConflictRecord{}, err
	}
	if !actor.AllowsScope(in.WorkspaceID, in.ProjectID, true) {
		return ConflictRecord{}, apperr.Forbidden("token scope does not permit opening conflicts in this scope")
	}
	kind, err := parseConflictKind(in.Kind)
	if err != nil {
		return ConflictRecord{}, err
	}
	scope, err := parseConflictScope(in.Scope)
	if err != nil {
		return ConflictRecord{}, err
	}
	if len(in.Contenders) == 0 {
		return ConflictRecord{}, apperr.Invalid("contenders must contain at least one entry")
	}
	if len(in.Contenders) > maxContenders {
		return ConflictRecord{}, apperr.Invalid(fmt.Sprintf("contenders must have at most %d entries", maxContenders))
	}
	contenders := make([]ConflictContender, 0, len(in.Contenders))
	for i, raw := range in.Contenders {
		source, err := cleanRequired(fmt.Sprintf("contenders[%d].source", i), raw.Source, maxNameFieldLength)
		if err != nil {
			return ConflictRecord{}, err
		}
		contenderScope, err := cleanRequired(fmt.Sprintf("contenders[%d].scope", i), raw.Scope, maxPolicyFloorLength)
		if err != nil {
			return ConflictRecord{}, err
		}
		author, err := cleanRequired(fmt.Sprintf("contenders[%d].author", i), raw.Author, maxNameFieldLength)
		if err != nil {
			return ConflictRecord{}, err
		}
		consequence, err := cleanOptionalText(fmt.Sprintf("contenders[%d].consequence", i), raw.Consequence, 4000)
		if err != nil {
			return ConflictRecord{}, err
		}
		contenders = append(contenders, ConflictContender{
			Source:      source,
			Scope:       contenderScope,
			Author:      author,
			Consequence: consequence,
		})
	}
	contendersJSON, err := json.Marshal(contenders)
	if err != nil {
		return ConflictRecord{}, apperr.Invalid(fmt.Sprintf("contenders are not JSON-serializable: %v", err))
	}
	requesterID, err := cleanRequired("requester_principal_id", in.RequesterPrincipalID, maxNameFieldLength)
	if err != nil {
		return ConflictRecord{}, err
	}
	requesterKind, err := cleanRequired("requester_kind", in.RequesterKind, 64)
	if err != nil {
		return ConflictRecord{}, err
	}
	requesterKind = strings.ToLower(requesterKind)
	if !samePrincipalID(requesterID, actor.PrincipalID) {
		return ConflictRecord{}, apperr.Forbidden("requester cannot be spoofed")
	}
	if !strings.EqualFold(requesterKind, strings.TrimSpace(actor.Kind)) {
		return ConflictRecord{}, apperr.Forbidden("requester cannot be spoofed")
	}
	policyFloor, err := cleanOptional("policy_floor_applied", in.PolicyFloorApplied, maxPolicyFloorLength)
	if err != nil {
		return ConflictRecord{}, err
	}
	hasDeadline := in.Deadline != nil
	var deadlineValue time.Time
	if hasDeadline {
		deadlineValue = in.Deadline.UTC()
	}

	var result ConflictRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		ws, project, err := resolveConflictScopeTx(ctx, tx, in.OrgID, scope, in.WorkspaceID, in.ProjectID)
		if err != nil {
			return err
		}
		if err := validateRequesterPrincipalTx(ctx, tx, in.OrgID, requesterID); err != nil {
			return err
		}
		conflictID, err := newID(id.PrefixConflict)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE conflict_record SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				kind = $kind,
				scope = $scope,
				contenders_json = $contenders_json,
				requester_principal_id = $requester_principal_id,
				requester_kind = $requester_kind,
				automated = $automated,
				state = 'open',
				policy_floor_applied = $policy_floor_applied,
				deadline = IF $has_deadline THEN $deadline ELSE NONE END;`,
			map[string]any{
				"id":                     conflictID,
				"org_id":                 in.OrgID,
				"workspace_id":           derefString(ws),
				"project_id":             derefString(project),
				"kind":                   kind,
				"scope":                  scope,
				"contenders_json":        string(contendersJSON),
				"requester_principal_id": requesterID,
				"requester_kind":         requesterKind,
				"automated":              in.Automated,
				"policy_floor_applied":   policyFloor,
				"has_deadline":           hasDeadline,
				"deadline":               deadlineValue,
			}); err != nil {
			return fmt.Errorf("governance: create conflict: %w", err)
		}
		created, err := loadConflictTx(ctx, tx, in.OrgID, conflictID)
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":        in.OrgID,
			"conflict_id":            conflictID,
			"kind":                   kind,
			"scope":                  scope,
			"state":                  "open",
			"automated":              in.Automated,
			"requester_principal_id": requesterID,
			"requester_kind":         requesterKind,
			"policy_floor_applied":   policyFloor,
			"contenders_count":       len(contenders),
		}
		payload := map[string]any{
			"organization_id":        in.OrgID,
			"conflict_id":            conflictID,
			"kind":                   kind,
			"scope":                  scope,
			"state":                  "open",
			"automated":              in.Automated,
			"requester_principal_id": requesterID,
			"requester_kind":         requesterKind,
			"policy_floor_applied":   policyFloor,
		}
		if created.WorkspaceID != nil {
			metadata["workspace_id"] = *created.WorkspaceID
			payload["workspace_id"] = *created.WorkspaceID
		}
		if created.ProjectID != nil {
			metadata["project_id"] = *created.ProjectID
			payload["project_id"] = *created.ProjectID
		}
		if created.Deadline != nil {
			metadata["deadline"] = *created.Deadline
			payload["deadline"] = *created.Deadline
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      derefString(created.WorkspaceID),
			ProjectID:        derefString(created.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "conflict.open",
			ResourceType:     "conflict",
			ResourceID:       conflictID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "conflict.opened",
				EntityType: "conflict",
				EntityID:   conflictID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = created
		return nil
	})
	if err != nil {
		return ConflictRecord{}, err
	}
	return result, nil
}

// ResolveConflict resolves an open or awaiting_user conflict.
//
// resolved_by_user requires a human actor principal and a nonblank reason.
// auto_resolved_requester applies the requester's instruction as fallback only
// when the record has a requester and no policy floor other than "" or "none"
// is recorded; a declared policy floor rejects the fallback with apperr.Conflict.
// expired_blocked records the blocked timeout outcome. Already resolved
// conflicts return apperr.Conflict.
func (s *Service) ResolveConflict(ctx context.Context, actor events.Actor, meta events.Meta, in ResolveConflictInput) (ConflictRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return ConflictRecord{}, err
	}
	conflictID, err := cleanRequired("conflict_id", in.ConflictID, maxShortFieldLength)
	if err != nil {
		return ConflictRecord{}, err
	}
	state, err := parseConflictState(in.State)
	if err != nil {
		return ConflictRecord{}, err
	}
	resolutionActor, err := cleanRequired("resolution_actor_principal_id", in.ResolutionActorPrincipalID, maxNameFieldLength)
	if err != nil {
		return ConflictRecord{}, err
	}
	if err := requireMatchingActor(actor, resolutionActor, "resolution_actor_principal_id"); err != nil {
		return ConflictRecord{}, err
	}
	reason, err := cleanRequired("resolution_reason", in.ResolutionReason, maxResolutionReasonLen)
	if err != nil {
		return ConflictRecord{}, err
	}

	var result ConflictRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		current, err := loadConflictTx(ctx, tx, in.OrgID, conflictID)
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(current.WorkspaceID), derefString(current.ProjectID), true) {
			return apperr.Forbidden("token scope does not permit resolving this conflict")
		}
		if current.State != "open" && current.State != "awaiting_user" {
			return apperr.Conflict(fmt.Sprintf("conflict is already resolved (state=%s)", current.State))
		}
		switch state {
		case "resolved_by_user":
			if !events.IsAdminActor(actor) {
				return apperr.Forbidden("only an administrative human principal can resolve a conflict as resolved_by_user")
			}
			if samePrincipalID(actor.PrincipalID, current.RequesterPrincipalID) {
				return apperr.Forbidden("requester cannot resolve their own conflict as resolved_by_user")
			}
		case "auto_resolved_requester":
			if !samePrincipalID(actor.PrincipalID, current.RequesterPrincipalID) {
				return apperr.Forbidden("only the requester can apply auto_resolved_requester")
			}
			floor := strings.ToLower(strings.TrimSpace(current.PolicyFloorApplied))
			if floor != "" && floor != "none" {
				return apperr.Conflict("policy floor prevents requester fallback").WithDetails(map[string]any{
					"conflict_id":          conflictID,
					"policy_floor_applied": current.PolicyFloorApplied,
				})
			}
			if strings.TrimSpace(current.RequesterPrincipalID) == "" {
				return apperr.Conflict("conflict has no requester to fall back to")
			}
		}

		if err := tx.Exec(ctx,
			`UPDATE conflict_record SET
				state = $state,
				resolution_actor_principal_id = $resolution_actor_principal_id,
				resolution_reason = $resolution_reason,
				resolved_at = time::now(),
				updated_at = time::now()
			WHERE id = type::record('conflict_record', $id) AND org_id = $org_id;`,
			map[string]any{
				"id":                            conflictID,
				"org_id":                        in.OrgID,
				"state":                         state,
				"resolution_actor_principal_id": resolutionActor,
				"resolution_reason":             reason,
			}); err != nil {
			return fmt.Errorf("governance: resolve conflict: %w", err)
		}
		updated, err := loadConflictTx(ctx, tx, in.OrgID, conflictID)
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":               in.OrgID,
			"conflict_id":                   conflictID,
			"kind":                          updated.Kind,
			"scope":                         updated.Scope,
			"state":                         updated.State,
			"policy_floor_applied":          updated.PolicyFloorApplied,
			"requester_principal_id":        updated.RequesterPrincipalID,
			"requester_kind":                updated.RequesterKind,
			"resolution_actor_principal_id": resolutionActor,
			"resolution_reason":             reason,
			"resolved_at":                   derefString(updated.ResolvedAt),
		}
		payload := map[string]any{
			"organization_id":               in.OrgID,
			"conflict_id":                   conflictID,
			"kind":                          updated.Kind,
			"scope":                         updated.Scope,
			"state":                         updated.State,
			"policy_floor_applied":          updated.PolicyFloorApplied,
			"requester_principal_id":        updated.RequesterPrincipalID,
			"resolution_actor_principal_id": resolutionActor,
			"resolution_reason":             reason,
			"resolved_at":                   derefString(updated.ResolvedAt),
		}
		if updated.WorkspaceID != nil {
			metadata["workspace_id"] = *updated.WorkspaceID
			payload["workspace_id"] = *updated.WorkspaceID
		}
		if updated.ProjectID != nil {
			metadata["project_id"] = *updated.ProjectID
			payload["project_id"] = *updated.ProjectID
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      derefString(updated.WorkspaceID),
			ProjectID:        derefString(updated.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "conflict.resolve",
			ResourceType:     "conflict",
			ResourceID:       conflictID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "conflict.resolved",
				EntityType: "conflict",
				EntityID:   conflictID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return ConflictRecord{}, err
	}
	return result, nil
}

// RequestDestructiveAction records a destructive action. The execution mode is
// normalized with agentmeta.NormalizeExecutionMode; non-autonomous or unknown
// modes require blocking confirmation (state awaiting_confirmation), while
// auto/turbo modes are recorded for post-hoc review (state recorded_for_review,
// review_state pending_review) without blocking.
func (s *Service) RequestDestructiveAction(ctx context.Context, actor events.Actor, meta events.Meta, in RequestDestructiveInput) (ConfirmationRecord, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return ConfirmationRecord{}, err
	}
	if !actor.AllowsScope(in.WorkspaceID, in.ProjectID, true) {
		return ConfirmationRecord{}, apperr.Forbidden("token scope does not permit requesting confirmations in this scope")
	}
	actionType, err := cleanRequired("action_type", in.ActionType, maxNameFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	actionDigest, err := cleanRequired("action_digest", in.ActionDigest, maxShortFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	targetType, err := cleanRequired("target_type", in.TargetType, maxNameFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	targetID, err := cleanRequired("target_id", in.TargetID, maxShortFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	targetVersion, err := cleanOptional("target_version", in.TargetVersion, maxShortFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	requesterID, err := cleanRequired("requester_principal_id", in.RequesterPrincipalID, maxNameFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	requesterKind, err := cleanRequired("requester_kind", in.RequesterKind, 64)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	requesterKind = strings.ToLower(requesterKind)
	if !samePrincipalID(requesterID, actor.PrincipalID) {
		return ConfirmationRecord{}, apperr.Forbidden("requester cannot be spoofed")
	}
	if !strings.EqualFold(requesterKind, strings.TrimSpace(actor.Kind)) {
		return ConfirmationRecord{}, apperr.Forbidden("requester cannot be spoofed")
	}

	// Client-supplied execution_mode/mode_source are never trusted. Existing
	// syntax validation is retained so malformed payloads still fail loudly.
	if hasControl(in.ExecutionMode) {
		return ConfirmationRecord{}, apperr.Invalid("execution_mode must not contain control characters")
	}
	if _, err := parseModeSource(in.ModeSource); err != nil {
		return ConfirmationRecord{}, err
	}
	hasExpires := in.ExpiresAt != nil
	var expiresValue time.Time
	if hasExpires {
		expiresValue = in.ExpiresAt.UTC()
	}

	var result ConfirmationRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		ws, project, err := resolveOptionalScopeTx(ctx, tx, in.OrgID, in.WorkspaceID, in.ProjectID)
		if err != nil {
			return err
		}
		if err := validateRequesterPrincipalTx(ctx, tx, in.OrgID, requesterID); err != nil {
			return err
		}
		mode, modeSource, err := deriveExecutionModeTx(ctx, tx, in.OrgID, actor)
		if err != nil {
			return err
		}
		requiresBlocking := !agentmeta.IsAutonomous(mode)
		state := "awaiting_confirmation"
		var reviewState *string
		if !requiresBlocking {
			state = "recorded_for_review"
			pending := "pending_review"
			reviewState = &pending
		}
		confirmationID, err := newID(id.PrefixConfirmation)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE confirmation_record SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				action_type = $action_type,
				action_digest = $action_digest,
				target_type = $target_type,
				target_id = $target_id,
				target_version = $target_version,
				requester_principal_id = $requester_principal_id,
				requester_kind = $requester_kind,
				execution_mode = $execution_mode,
				mode_source = $mode_source,
				state = $state,
				requires_blocking = $requires_blocking,
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END,
				review_state = IF $has_review_state THEN $review_state ELSE NONE END;`,
			map[string]any{
				"id":                     confirmationID,
				"org_id":                 in.OrgID,
				"workspace_id":           derefString(ws),
				"project_id":             derefString(project),
				"action_type":            actionType,
				"action_digest":          actionDigest,
				"target_type":            targetType,
				"target_id":              targetID,
				"target_version":         targetVersion,
				"requester_principal_id": requesterID,
				"requester_kind":         requesterKind,
				"execution_mode":         string(mode),
				"mode_source":            modeSource,
				"state":                  state,
				"requires_blocking":      requiresBlocking,
				"has_expires":            hasExpires,
				"expires_at":             expiresValue,
				"has_review_state":       reviewState != nil,
				"review_state":           derefString(reviewState),
			}); err != nil {
			return fmt.Errorf("governance: create confirmation: %w", err)
		}
		created, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":        in.OrgID,
			"confirmation_id":        confirmationID,
			"action_type":            actionType,
			"action_digest":          actionDigest,
			"target_type":            targetType,
			"target_id":              targetID,
			"target_version":         targetVersion,
			"requester_principal_id": requesterID,
			"requester_kind":         requesterKind,
			"execution_mode":         string(mode),
			"mode_source":            modeSource,
			"requires_blocking":      requiresBlocking,
			"state":                  state,
		}
		payload := map[string]any{
			"organization_id":        in.OrgID,
			"confirmation_id":        confirmationID,
			"action_type":            actionType,
			"action_digest":          actionDigest,
			"target_type":            targetType,
			"target_id":              targetID,
			"target_version":         targetVersion,
			"requester_principal_id": requesterID,
			"requester_kind":         requesterKind,
			"execution_mode":         string(mode),
			"mode_source":            modeSource,
			"requires_blocking":      requiresBlocking,
			"state":                  state,
		}
		eventType := "confirmation.recorded_for_review"
		if requiresBlocking {
			eventType = "confirmation.requested"
		} else {
			metadata["review_state"] = "pending_review"
			payload["review_state"] = "pending_review"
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
			Action:           "confirmation.request",
			ResourceType:     "confirmation",
			ResourceID:       confirmationID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  eventType,
				EntityType: "confirmation",
				EntityID:   confirmationID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = created
		return nil
	})
	if err != nil {
		return ConfirmationRecord{}, err
	}
	return result, nil
}

// DecideConfirmation approves or denies a blocking confirmation awaiting
// decision. The approver must differ from the requester. Denial requires a
// nonblank reason. A confirmation whose expires_at is at or before now is
// persisted as state "expired" (with an audit/outbox record) and the call
// returns apperr.Conflict. Decisions on non-blocking or terminal records return
// apperr.Conflict.
func (s *Service) DecideConfirmation(ctx context.Context, actor events.Actor, meta events.Meta, in DecideConfirmationInput) (ConfirmationRecord, error) {
	if err := requireAdminHumanActor(actor, in.OrgID); err != nil {
		return ConfirmationRecord{}, err
	}
	confirmationID, err := cleanRequired("confirmation_id", in.ConfirmationID, maxShortFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	approverID, err := cleanRequired("approver_principal_id", in.ApproverPrincipalID, maxNameFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	if err := requireMatchingActor(actor, approverID, "approver_principal_id"); err != nil {
		return ConfirmationRecord{}, err
	}
	reason, err := cleanOptionalText("reason", in.Reason, maxResolutionReasonLen)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	reason = strings.TrimSpace(reason)
	if !in.Approve && reason == "" {
		return ConfirmationRecord{}, apperr.Invalid("reason is required when denying a confirmation")
	}

	var result ConfirmationRecord
	expired := false
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		current, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(current.WorkspaceID), derefString(current.ProjectID), true) {
			return apperr.Forbidden("token scope does not permit deciding this confirmation")
		}
		if current.State != "awaiting_confirmation" || !current.RequiresBlocking {
			return apperr.Conflict(fmt.Sprintf("confirmation is not awaiting a decision (state=%s)", current.State))
		}
		if samePrincipalID(actor.PrincipalID, current.RequesterPrincipalID) || samePrincipalID(approverID, current.RequesterPrincipalID) {
			return apperr.Forbidden("requester cannot decide their own confirmation")
		}
		if current.ExpiresAt != nil {
			expiresAt, err := time.Parse(time.RFC3339Nano, *current.ExpiresAt)
			if err != nil {
				return fmt.Errorf("governance: decode confirmation expires_at: %w", err)
			}
			if !time.Now().UTC().Before(expiresAt.UTC()) {
				if err := tx.Exec(ctx,
					`UPDATE confirmation_record SET state = 'expired', updated_at = time::now()
					WHERE id = type::record('confirmation_record', $id) AND org_id = $org_id;`,
					map[string]any{"id": confirmationID, "org_id": in.OrgID}); err != nil {
					return fmt.Errorf("governance: expire confirmation: %w", err)
				}
				updated, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
				if err != nil {
					return err
				}
				if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
					OrgID:            in.OrgID,
					WorkspaceID:      derefString(updated.WorkspaceID),
					ProjectID:        derefString(updated.ProjectID),
					ActorPrincipalID: actor.PrincipalID,
					ActorKind:        actor.Kind,
					Action:           "confirmation.expire",
					ResourceType:     "confirmation",
					ResourceID:       confirmationID,
					Outcome:          "success",
					RequestID:        meta.RequestID,
					TraceID:          meta.TraceID,
					Metadata: map[string]any{
						"organization_id":        in.OrgID,
						"confirmation_id":        confirmationID,
						"state":                  "expired",
						"requester_principal_id": updated.RequesterPrincipalID,
						"action_type":            updated.ActionType,
					},
					Outbox: &events.OutboxInput{
						EventType:  "confirmation.expired",
						EntityType: "confirmation",
						EntityID:   confirmationID,
						Payload: map[string]any{
							"organization_id": in.OrgID,
							"confirmation_id": confirmationID,
							"state":           "expired",
						},
					},
				}); err != nil {
					return err
				}
				expired = true
				return nil
			}
		}

		nextState := "denied"
		eventType := "confirmation.denied"
		if in.Approve {
			nextState = "approved"
			eventType = "confirmation.approved"
		}
		if err := tx.Exec(ctx,
			`UPDATE confirmation_record SET
				state = $state,
				approver_principal_id = $approver_principal_id,
				decided_at = time::now(),
				updated_at = time::now()
			WHERE id = type::record('confirmation_record', $id) AND org_id = $org_id;`,
			map[string]any{
				"id":                    confirmationID,
				"org_id":                in.OrgID,
				"state":                 nextState,
				"approver_principal_id": approverID,
			}); err != nil {
			return fmt.Errorf("governance: decide confirmation: %w", err)
		}
		updated, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":        in.OrgID,
			"confirmation_id":        confirmationID,
			"action_type":            updated.ActionType,
			"action_digest":          updated.ActionDigest,
			"target_type":            updated.TargetType,
			"target_id":              updated.TargetID,
			"target_version":         updated.TargetVersion,
			"requester_principal_id": updated.RequesterPrincipalID,
			"requester_kind":         updated.RequesterKind,
			"execution_mode":         updated.ExecutionMode,
			"mode_source":            updated.ModeSource,
			"state":                  updated.State,
			"approve":                in.Approve,
			"approver_principal_id":  approverID,
			"reason":                 reason,
			"decided_at":             derefString(updated.DecidedAt),
		}
		payload := map[string]any{
			"organization_id":        in.OrgID,
			"confirmation_id":        confirmationID,
			"action_type":            updated.ActionType,
			"action_digest":          updated.ActionDigest,
			"target_type":            updated.TargetType,
			"target_id":              updated.TargetID,
			"target_version":         updated.TargetVersion,
			"requester_principal_id": updated.RequesterPrincipalID,
			"state":                  updated.State,
			"approve":                in.Approve,
			"approver_principal_id":  approverID,
			"reason":                 reason,
			"decided_at":             derefString(updated.DecidedAt),
		}
		if updated.WorkspaceID != nil {
			metadata["workspace_id"] = *updated.WorkspaceID
			payload["workspace_id"] = *updated.WorkspaceID
		}
		if updated.ProjectID != nil {
			metadata["project_id"] = *updated.ProjectID
			payload["project_id"] = *updated.ProjectID
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      derefString(updated.WorkspaceID),
			ProjectID:        derefString(updated.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "confirmation.decide",
			ResourceType:     "confirmation",
			ResourceID:       confirmationID,
			Outcome:          nextState,
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  eventType,
				EntityType: "confirmation",
				EntityID:   confirmationID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return ConfirmationRecord{}, err
	}
	if expired {
		return ConfirmationRecord{}, apperr.Conflict("confirmation has expired").WithDetails(map[string]any{
			"confirmation_id": confirmationID,
			"state":           "expired",
		})
	}
	return result, nil
}

// ReviewRecordedAction marks a non-blocking recorded action as reviewed. Only
// records in state recorded_for_review with pending_review are reviewable;
// other states return apperr.Conflict.
func (s *Service) ReviewRecordedAction(ctx context.Context, actor events.Actor, meta events.Meta, in ReviewConfirmationInput) (ConfirmationRecord, error) {
	if err := requireAdminHumanActor(actor, in.OrgID); err != nil {
		return ConfirmationRecord{}, err
	}
	confirmationID, err := cleanRequired("confirmation_id", in.ConfirmationID, maxShortFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	reviewerID, err := cleanRequired("reviewer_principal_id", in.ReviewerPrincipalID, maxNameFieldLength)
	if err != nil {
		return ConfirmationRecord{}, err
	}
	if err := requireMatchingActor(actor, reviewerID, "reviewer_principal_id"); err != nil {
		return ConfirmationRecord{}, err
	}
	notes, err := cleanOptionalText("notes", in.Notes, maxReviewNotesLen)
	if err != nil {
		return ConfirmationRecord{}, err
	}

	var result ConfirmationRecord
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		current, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
		if err != nil {
			return err
		}
		if !actor.AllowsScope(derefString(current.WorkspaceID), derefString(current.ProjectID), true) {
			return apperr.Forbidden("token scope does not permit reviewing this confirmation")
		}
		if current.State != "recorded_for_review" || current.RequiresBlocking {
			return apperr.Conflict(fmt.Sprintf("confirmation is not recorded for review (state=%s)", current.State))
		}
		if current.ReviewState == nil || *current.ReviewState != "pending_review" {
			return apperr.Conflict("confirmation has already been reviewed")
		}
		if samePrincipalID(actor.PrincipalID, current.RequesterPrincipalID) || samePrincipalID(reviewerID, current.RequesterPrincipalID) {
			return apperr.Forbidden("requester cannot review their own confirmation")
		}
		hasNotes := strings.TrimSpace(notes) != ""
		if err := tx.Exec(ctx,
			`UPDATE confirmation_record SET
				state = 'reviewed',
				review_state = 'reviewed',
				review_actor_principal_id = $review_actor_principal_id,
				review_notes = IF $has_review_notes THEN $review_notes ELSE NONE END,
				updated_at = time::now()
			WHERE id = type::record('confirmation_record', $id) AND org_id = $org_id;`,
			map[string]any{
				"id":                        confirmationID,
				"org_id":                    in.OrgID,
				"review_actor_principal_id": reviewerID,
				"has_review_notes":          hasNotes,
				"review_notes":              notes,
			}); err != nil {
			return fmt.Errorf("governance: review confirmation: %w", err)
		}
		updated, err := loadConfirmationTx(ctx, tx, in.OrgID, confirmationID)
		if err != nil {
			return err
		}

		metadata := map[string]any{
			"organization_id":           in.OrgID,
			"confirmation_id":           confirmationID,
			"action_type":               updated.ActionType,
			"action_digest":             updated.ActionDigest,
			"target_type":               updated.TargetType,
			"target_id":                 updated.TargetID,
			"target_version":            updated.TargetVersion,
			"requester_principal_id":    updated.RequesterPrincipalID,
			"execution_mode":            updated.ExecutionMode,
			"mode_source":               updated.ModeSource,
			"state":                     updated.State,
			"review_state":              derefString(updated.ReviewState),
			"review_actor_principal_id": reviewerID,
			"review_notes":              notes,
		}
		payload := map[string]any{
			"organization_id":           in.OrgID,
			"confirmation_id":           confirmationID,
			"action_type":               updated.ActionType,
			"action_digest":             updated.ActionDigest,
			"target_type":               updated.TargetType,
			"target_id":                 updated.TargetID,
			"target_version":            updated.TargetVersion,
			"requester_principal_id":    updated.RequesterPrincipalID,
			"state":                     updated.State,
			"review_state":              "reviewed",
			"review_actor_principal_id": reviewerID,
			"review_notes":              notes,
		}
		if updated.WorkspaceID != nil {
			metadata["workspace_id"] = *updated.WorkspaceID
			payload["workspace_id"] = *updated.WorkspaceID
		}
		if updated.ProjectID != nil {
			metadata["project_id"] = *updated.ProjectID
			payload["project_id"] = *updated.ProjectID
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      derefString(updated.WorkspaceID),
			ProjectID:        derefString(updated.ProjectID),
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "confirmation.review",
			ResourceType:     "confirmation",
			ResourceID:       confirmationID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "confirmation.reviewed",
				EntityType: "confirmation",
				EntityID:   confirmationID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return ConfirmationRecord{}, err
	}
	return result, nil
}

func validateProjectFilterRead(ctx context.Context, s *store.Store, orgID, projectID string) error {
	if projectID == "" {
		return nil
	}
	rows, err := queryRows(ctx, s,
		`SELECT record::id(id) AS id FROM project WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return fmt.Errorf("governance: read project filter: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound("project not found")
	}
	return nil
}

func normalizeListLimitArg(limit []int) int {
	if len(limit) == 0 || limit[0] <= 0 {
		return defaultListLimit
	}
	if limit[0] > maxListLimit {
		return maxListLimit
	}
	return limit[0]
}

func sortConflicts(rows []ConflictRecord) {
	type sortItem struct {
		rec   ConflictRecord
		ts    time.Time
		valid bool
	}
	items := make([]sortItem, len(rows))
	for i := range rows {
		ts, err := time.Parse(time.RFC3339Nano, rows[i].CreatedAt)
		items[i] = sortItem{rec: rows[i], ts: ts, valid: err == nil}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.valid && b.valid {
			if !a.ts.Equal(b.ts) {
				return a.ts.Before(b.ts)
			}
			return a.rec.ID < b.rec.ID
		}
		if a.rec.CreatedAt != b.rec.CreatedAt {
			return a.rec.CreatedAt < b.rec.CreatedAt
		}
		return a.rec.ID < b.rec.ID
	})
	for i := range items {
		rows[i] = items[i].rec
	}
}

func sortConfirmations(rows []ConfirmationRecord) {
	type sortItem struct {
		rec   ConfirmationRecord
		ts    time.Time
		valid bool
	}
	items := make([]sortItem, len(rows))
	for i := range rows {
		ts, err := time.Parse(time.RFC3339Nano, rows[i].CreatedAt)
		items[i] = sortItem{rec: rows[i], ts: ts, valid: err == nil}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.valid && b.valid {
			if !a.ts.Equal(b.ts) {
				return a.ts.Before(b.ts)
			}
			return a.rec.ID < b.rec.ID
		}
		if a.rec.CreatedAt != b.rec.CreatedAt {
			return a.rec.CreatedAt < b.rec.CreatedAt
		}
		return a.rec.ID < b.rec.ID
	})
	for i := range items {
		rows[i] = items[i].rec
	}
}

// ListPendingConflicts returns conflicts in non-terminal states (open,
// awaiting_user) for orgID. When projectID is nonblank it must belong to orgID
// and results are restricted to that project; blank returns all pending
// conflicts in the organization. Results are ordered oldest first and the slice
// is never nil. An optional limit defaults to 200 and is capped at 200.
func (s *Service) ListPendingConflicts(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]ConflictRecord, error) {
	items, _, err := s.ListPendingConflictsPage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListPendingConflictsPage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]ConflictRecord, bool, error) {
	if err := requireOrgRead(actor, orgID); err != nil {
		return nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, false, errors.New("governance: store is not configured")
	}
	project := strings.TrimSpace(projectID)
	if err := validateProjectFilterRead(ctx, s.s, orgID, project); err != nil {
		return nil, false, err
	}
	query := `SELECT ` + conflictProjection + ` FROM conflict_record
		WHERE org_id = $org_id AND state IN ['open', 'awaiting_user']`
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if project != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = project
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("governance: list pending conflicts: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	result := make([]ConflictRecord, 0, len(rows))
	for _, row := range rows {
		rec, err := decodeConflict(row)
		if err != nil {
			return nil, false, err
		}
		result = append(result, rec)
	}
	sortConflicts(result)
	return result, hasMore, nil
}

// ListAwaitingConfirmations returns blocking destructive actions in state
// awaiting_confirmation for orgID. When projectID is nonblank it must belong to
// orgID and results are restricted to that project; blank returns all awaiting
// confirmations in the organization. Results are ordered oldest first and the
// slice is never nil. An optional limit defaults to 200 and is capped at 200.
func (s *Service) ListAwaitingConfirmations(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]ConfirmationRecord, error) {
	items, _, err := s.ListAwaitingConfirmationsPage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListAwaitingConfirmationsPage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]ConfirmationRecord, bool, error) {
	if err := requireOrgRead(actor, orgID); err != nil {
		return nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, false, errors.New("governance: store is not configured")
	}
	project := strings.TrimSpace(projectID)
	if err := validateProjectFilterRead(ctx, s.s, orgID, project); err != nil {
		return nil, false, err
	}
	query := `SELECT ` + confirmationProjection + ` FROM confirmation_record
		WHERE org_id = $org_id AND state = 'awaiting_confirmation' AND requires_blocking = true`
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if project != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = project
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("governance: list awaiting confirmations: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	result := make([]ConfirmationRecord, 0, len(rows))
	for _, row := range rows {
		rec, err := decodeConfirmation(row)
		if err != nil {
			return nil, false, err
		}
		result = append(result, rec)
	}
	sortConfirmations(result)
	return result, hasMore, nil
}

// ListReviewQueue returns non-blocking recorded destructive actions awaiting
// post-hoc review (state recorded_for_review, review_state pending_review) for
// orgID. When projectID is nonblank it must belong to orgID and results are
// restricted to that project; blank returns all pending review items in the
// organization. Results are ordered oldest first and the slice is never nil. An
// optional limit defaults to 200 and is capped at 200.
func (s *Service) ListReviewQueue(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]ConfirmationRecord, error) {
	items, _, err := s.ListReviewQueuePage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListReviewQueuePage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]ConfirmationRecord, bool, error) {
	if err := requireOrgRead(actor, orgID); err != nil {
		return nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, false, errors.New("governance: store is not configured")
	}
	project := strings.TrimSpace(projectID)
	if err := validateProjectFilterRead(ctx, s.s, orgID, project); err != nil {
		return nil, false, err
	}
	query := `SELECT ` + confirmationProjection + ` FROM confirmation_record
		WHERE org_id = $org_id AND state = 'recorded_for_review' AND review_state = 'pending_review'`
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if project != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = project
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("governance: list review queue: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	result := make([]ConfirmationRecord, 0, len(rows))
	for _, row := range rows {
		rec, err := decodeConfirmation(row)
		if err != nil {
			return nil, false, err
		}
		result = append(result, rec)
	}
	sortConfirmations(result)
	return result, hasMore, nil
}
