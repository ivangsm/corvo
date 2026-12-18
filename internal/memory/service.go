package memory

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts = 8

	memoryProjection = `record::id(id) AS id, org_id, workspace_id, project_id, key, content,
		digest, head_hash, revision, archived, created_by, updated_by,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	revisionProjection = `record::id(id) AS id, memory_id, org_id, workspace_id, project_id,
		seq, parent_hash, hash, content, digest, rationale, author_principal_id,
		author_kind, forced, links_json, type::string(created_at) AS created_at`
	anchorProjection = `record::id(id) AS id, org_id, workspace_id, project_id, kind, ref, label,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	edgeProjection = `record::id(id) AS id, org_id, workspace_id, project_id, from_anchor_id,
		to_anchor_id, relation, evidence, source, active,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	manifestProjection = `record::id(id) AS id, key, digest, revision, head_hash,
		type::string(updated_at) AS updated_at`
)

// Service implements versioned memory and the evidence graph. Every mutation
// writes its domain rows, audit event, and outbox event in one transaction.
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
		return errors.New("memory: store is not configured")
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
			return fmt.Errorf("memory: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

func (s *Service) requireStore() (*store.Store, error) {
	if s == nil || s.s == nil {
		return nil, errors.New("memory: store is not configured")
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
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// requiredToken trims raw and requires a non-empty value without control
// characters. It is used for opaque identifiers and short structured tokens.
func requiredToken(field, raw string) (string, error) {
	if hasControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	return value, nil
}

// requiredText requires non-blank text and preserves it verbatim.
func requiredText(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	return nil
}

func requireNonBlankID(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	return nil
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("memory: generate %s id: %w", prefix, err)
	}
	return value, nil
}

type projectScope struct {
	ID          string
	OrgID       string
	WorkspaceID string
}

func (s *Service) projectRead(ctx context.Context, orgID, projectID string) (projectScope, error) {
	st, err := s.requireStore()
	if err != nil {
		return projectScope{}, err
	}
	rows, err := queryRows(ctx, st,
		`SELECT record::id(id) AS id, org_id, workspace_id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return projectScope{}, fmt.Errorf("memory: read project: %w", err)
	}
	if len(rows) != 1 {
		return projectScope{}, apperr.NotFound("project not found")
	}
	return decodeProjectScope(rows[0]), nil
}

func projectTx(ctx context.Context, tx *store.Tx, orgID, projectID string) (projectScope, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id, org_id, workspace_id FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": projectID, "org_id": orgID})
	if err != nil {
		return projectScope{}, fmt.Errorf("memory: read project: %w", err)
	}
	if len(rows) != 1 {
		return projectScope{}, apperr.NotFound("project not found")
	}
	return decodeProjectScope(rows[0]), nil
}

func decodeProjectScope(row map[string]any) projectScope {
	return projectScope{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
	}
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

func decodeMemory(row map[string]any) (Memory, error) {
	revision, ok := intValue(row["revision"])
	if !ok {
		return Memory{}, fmt.Errorf("memory: decode memory revision: unexpected %T", row["revision"])
	}
	archived, ok := boolValue(row["archived"])
	if !ok {
		return Memory{}, fmt.Errorf("memory: decode memory archived: unexpected %T", row["archived"])
	}
	return Memory{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
		ProjectID:   stringValue(row["project_id"]),
		Key:         stringValue(row["key"]),
		Content:     stringValue(row["content"]),
		Digest:      stringValue(row["digest"]),
		HeadHash:    stringValue(row["head_hash"]),
		Revision:    revision,
		Archived:    archived,
		CreatedBy:   stringValue(row["created_by"]),
		UpdatedBy:   stringValue(row["updated_by"]),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeRevision(row map[string]any) (Revision, error) {
	seq, ok := intValue(row["seq"])
	if !ok {
		return Revision{}, fmt.Errorf("memory: decode revision seq: unexpected %T", row["seq"])
	}
	forced, ok := boolValue(row["forced"])
	if !ok {
		return Revision{}, fmt.Errorf("memory: decode revision forced: unexpected %T", row["forced"])
	}
	return Revision{
		ID:                stringValue(row["id"]),
		MemoryID:          stringValue(row["memory_id"]),
		OrgID:             stringValue(row["org_id"]),
		WorkspaceID:       stringValue(row["workspace_id"]),
		ProjectID:         stringValue(row["project_id"]),
		Seq:               seq,
		ParentHash:        stringValue(row["parent_hash"]),
		Hash:              stringValue(row["hash"]),
		Content:           stringValue(row["content"]),
		Digest:            stringValue(row["digest"]),
		Rationale:         stringValue(row["rationale"]),
		AuthorPrincipalID: stringValue(row["author_principal_id"]),
		AuthorKind:        stringValue(row["author_kind"]),
		Forced:            forced,
		LinksJSON:         optionalString(row, "links_json"),
		CreatedAt:         stringValue(row["created_at"]),
	}, nil
}

func decodeAnchor(row map[string]any) (Anchor, error) {
	return Anchor{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
		ProjectID:   stringValue(row["project_id"]),
		Kind:        stringValue(row["kind"]),
		Ref:         stringValue(row["ref"]),
		Label:       optionalString(row, "label"),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeEdge(row map[string]any) (Edge, error) {
	active, ok := boolValue(row["active"])
	if !ok {
		return Edge{}, fmt.Errorf("memory: decode edge active: unexpected %T", row["active"])
	}
	return Edge{
		ID:           stringValue(row["id"]),
		OrgID:        stringValue(row["org_id"]),
		WorkspaceID:  stringValue(row["workspace_id"]),
		ProjectID:    stringValue(row["project_id"]),
		FromAnchorID: stringValue(row["from_anchor_id"]),
		ToAnchorID:   stringValue(row["to_anchor_id"]),
		Relation:     stringValue(row["relation"]),
		Evidence:     stringValue(row["evidence"]),
		Source:       stringValue(row["source"]),
		Active:       active,
		CreatedAt:    stringValue(row["created_at"]),
		UpdatedAt:    stringValue(row["updated_at"]),
	}, nil
}
