// Package auditview provides read-only projections over the audit and outbox
// tables for human-facing surfaces such as the web panel. It never mutates
// audit or outbox rows and keeps all SurrealQL queries out of presentation
// packages.
package auditview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	// DefaultLimit is used when a caller passes a non-positive limit.
	DefaultLimit = 50
	// MaxLimit caps page sizes returned by this service.
	MaxLimit = 200

	maxReasonRunes = 300
)

// AuditEvent is one immutable row of a project's audit hash chain.
type AuditEvent struct {
	ID               string `json:"id"`
	OrgID            string `json:"org_id"`
	WorkspaceID      string `json:"workspace_id"`
	ProjectID        string `json:"project_id"`
	ChainID          string `json:"chain_id"`
	ChainSeq         int    `json:"chain_seq"`
	ActorPrincipalID string `json:"actor_principal_id"`
	ActorKind        string `json:"actor_kind"`
	Action           string `json:"action"`
	ResourceType     string `json:"resource_type"`
	ResourceID       string `json:"resource_id"`
	Outcome          string `json:"outcome"`
	RequestID        string `json:"request_id"`
	TraceID          string `json:"trace_id"`
	BeforeHash       string `json:"before_hash"`
	AfterHash        string `json:"after_hash"`
	MetadataJSON     string `json:"metadata_json"`
	PreviousHash     string `json:"previous_hash"`
	Hash             string `json:"hash"`
	CreatedAt        string `json:"created_at"`
}

// AuditPage is one chain-ordered page of project audit events.
type AuditPage struct {
	Events       []AuditEvent `json:"events"`
	NextAfterSeq int          `json:"next_after_seq"`
	HasMore      bool         `json:"has_more"`
}

// OutboxEvent is one durable outbox row in the caller's organization.
type OutboxEvent struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Sequence    int    `json:"sequence"`
	EventType   string `json:"event_type"`
	EntityType  string `json:"entity_type"`
	EntityID    string `json:"entity_id"`
	PayloadJSON string `json:"payload_json"`
	CreatedAt   string `json:"created_at"`
}

// VerifyResult reports the outcome of verifying a project's audit chain.
type VerifyResult struct {
	ChainID  string
	Verified bool
	Reason   string
}

// Service exposes read-only audit and outbox views over a Store.
type Service struct {
	s *store.Store
}

// New returns a read-only audit view service backed by s.
func New(s *store.Store) *Service {
	return &Service{s: s}
}

func (s *Service) requireStore() (*store.Store, error) {
	if s == nil || s.s == nil {
		return nil, errors.New("auditview: store is not configured")
	}
	return s.s, nil
}

func requireOrgActor(actor events.Actor) error {
	if strings.TrimSpace(actor.OrgID) == "" {
		return apperr.Forbidden("actor is not allowed to access this organization")
	}
	return nil
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > MaxLimit {
		return MaxLimit
	}
	return limit
}

func validateProject(ctx context.Context, st *store.Store, orgID, projectID string) (string, error) {
	cleanProjectID := strings.TrimSpace(projectID)
	if cleanProjectID == "" {
		return "", apperr.Invalid("project_id is required")
	}
	rows, err := queryRows(ctx, st,
		`SELECT record::id(id) AS id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": cleanProjectID, "org_id": orgID})
	if err != nil {
		return "", fmt.Errorf("auditview: read project: %w", err)
	}
	if len(rows) == 0 {
		return "", apperr.NotFound("project not found")
	}
	return cleanProjectID, nil
}

// ListProjectAuditEvents returns project audit events in chain order starting
// after afterSeq. Events are always filtered by the actor's organization and
// the validated project; the returned slice is never nil.
func (s *Service) ListProjectAuditEvents(ctx context.Context, actor events.Actor, projectID string, afterSeq, limit int) (AuditPage, error) {
	if err := requireOrgActor(actor); err != nil {
		return AuditPage{}, err
	}
	st, err := s.requireStore()
	if err != nil {
		return AuditPage{}, err
	}
	if afterSeq < 0 {
		return AuditPage{}, apperr.Invalid("after_seq must be non-negative")
	}
	cleanProjectID, err := validateProject(ctx, st, actor.OrgID, projectID)
	if err != nil {
		return AuditPage{}, err
	}
	limit = normalizeLimit(limit)
	chainID := events.ChainID(events.RecordParams{OrgID: actor.OrgID, ProjectID: cleanProjectID})
	rows, err := queryRows(ctx, st,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
			actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
			request_id, trace_id, before_hash, after_hash, metadata_json,
			previous_hash, hash, type::string(created_at) AS created_at
		FROM audit_event
		WHERE org_id = $org_id AND project_id = $project_id AND chain_id = $chain_id
			AND chain_seq > $after_seq
		ORDER BY chain_seq ASC LIMIT $limit;`,
		map[string]any{
			"org_id":     actor.OrgID,
			"project_id": cleanProjectID,
			"chain_id":   chainID,
			"after_seq":  afterSeq,
			"limit":      limit + 1,
		})
	if err != nil {
		return AuditPage{}, fmt.Errorf("auditview: list project audit events: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]AuditEvent, 0, len(rows))
	nextAfterSeq := afterSeq
	for _, row := range rows {
		seq, ok := intValue(row["chain_seq"])
		if !ok {
			return AuditPage{}, fmt.Errorf("auditview: decode audit chain_seq: unexpected %T", row["chain_seq"])
		}
		event := AuditEvent{
			ID:               stringValue(row["id"]),
			OrgID:            stringValue(row["org_id"]),
			WorkspaceID:      stringValue(row["workspace_id"]),
			ProjectID:        stringValue(row["project_id"]),
			ChainID:          stringValue(row["chain_id"]),
			ChainSeq:         seq,
			ActorPrincipalID: stringValue(row["actor_principal_id"]),
			ActorKind:        stringValue(row["actor_kind"]),
			Action:           stringValue(row["action"]),
			ResourceType:     stringValue(row["resource_type"]),
			ResourceID:       stringValue(row["resource_id"]),
			Outcome:          stringValue(row["outcome"]),
			RequestID:        stringValue(row["request_id"]),
			TraceID:          stringValue(row["trace_id"]),
			BeforeHash:       stringValue(row["before_hash"]),
			AfterHash:        stringValue(row["after_hash"]),
			MetadataJSON:     stringValue(row["metadata_json"]),
			PreviousHash:     stringValue(row["previous_hash"]),
			Hash:             stringValue(row["hash"]),
			CreatedAt:        stringValue(row["created_at"]),
		}
		out = append(out, event)
		nextAfterSeq = seq
	}
	return AuditPage{Events: out, NextAfterSeq: nextAfterSeq, HasMore: hasMore}, nil
}

// ListOutboxEvents returns recent outbox events for the actor's organization,
// newest sequence first. When projectID is nonblank it must belong to the
// organization and results are restricted to that project. The returned slice
// is never nil.
func (s *Service) ListOutboxEvents(ctx context.Context, actor events.Actor, projectID string, limit int) ([]OutboxEvent, error) {
	if err := requireOrgActor(actor); err != nil {
		return nil, err
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, err
	}
	limit = normalizeLimit(limit)
	cleanProjectID := strings.TrimSpace(projectID)
	if cleanProjectID != "" {
		cleanProjectID, err = validateProject(ctx, st, actor.OrgID, cleanProjectID)
		if err != nil {
			return nil, err
		}
	}
	query := `SELECT record::id(id) AS id, org_id, workspace_id, project_id, sequence,
			event_type, entity_type, entity_id, payload_json, type::string(created_at) AS created_at
		FROM outbox_event
		WHERE org_id = $org_id`
	vars := map[string]any{"org_id": actor.OrgID, "limit": limit}
	if cleanProjectID != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = cleanProjectID
	}
	query += ` ORDER BY sequence DESC LIMIT $limit;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, fmt.Errorf("auditview: list outbox events: %w", err)
	}
	out := make([]OutboxEvent, 0, len(rows))
	for _, row := range rows {
		seq, ok := intValue(row["sequence"])
		if !ok {
			return nil, fmt.Errorf("auditview: decode outbox sequence: unexpected %T", row["sequence"])
		}
		out = append(out, OutboxEvent{
			ID:          stringValue(row["id"]),
			OrgID:       stringValue(row["org_id"]),
			WorkspaceID: stringValue(row["workspace_id"]),
			ProjectID:   stringValue(row["project_id"]),
			Sequence:    seq,
			EventType:   stringValue(row["event_type"]),
			EntityType:  stringValue(row["entity_type"]),
			EntityID:    stringValue(row["entity_id"]),
			PayloadJSON: stringValue(row["payload_json"]),
			CreatedAt:   stringValue(row["created_at"]),
		})
	}
	return out, nil
}

// VerifyProjectChain verifies the project audit chain for the actor's
// organization. Validation, project-scoping, and operational verification
// errors are returned as errors; only a chain integrity failure is reported as
// Verified=false with a sanitized Reason and a nil error so callers can render
// the outcome directly.
func (s *Service) VerifyProjectChain(ctx context.Context, actor events.Actor, projectID string) (VerifyResult, error) {
	if err := requireOrgActor(actor); err != nil {
		return VerifyResult{}, err
	}
	st, err := s.requireStore()
	if err != nil {
		return VerifyResult{}, err
	}
	cleanProjectID, err := validateProject(ctx, st, actor.OrgID, projectID)
	if err != nil {
		return VerifyResult{}, err
	}
	chainID := events.ChainID(events.RecordParams{OrgID: actor.OrgID, ProjectID: cleanProjectID})
	if err := events.VerifyChain(ctx, st, chainID); err != nil {
		if !errors.Is(err, events.ErrChainIntegrity) {
			return VerifyResult{}, fmt.Errorf("auditview: verify audit chain %s: %w", chainID, err)
		}
		reason := "audit chain integrity violation"
		var integrity *events.ChainIntegrityError
		if errors.As(err, &integrity) && integrity.Reason != "" {
			reason += ": " + integrity.Reason
		}
		return VerifyResult{ChainID: chainID, Verified: false, Reason: sanitizeReason(reason)}, nil
	}
	return VerifyResult{ChainID: chainID, Verified: true}, nil
}

func sanitizeReason(msg string) string {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "select ") || strings.Contains(lower, " from ") {
		return "audit chain verification failed"
	}
	var b strings.Builder
	for _, r := range msg {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	runes := []rune(clean)
	if len(runes) > maxReasonRunes {
		clean = string(runes[:maxReasonRunes])
	}
	if clean == "" {
		return "audit chain verification failed"
	}
	return clean
}

func queryRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := s.Query(ctx, query, vars)
	return decodeRows(res, err)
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

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
