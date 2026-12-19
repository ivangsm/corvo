package retrieval

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts   = 8
	maxContentBytes = 1 << 20
	defaultLimit    = 10
	maxLimit        = 50

	chunkIDPrefix  = "chk"
	vectorIDPrefix = "vec"

	statusReady   = "ready"
	statusFailed  = "failed"
	statusPending = "pending"

	actionMemoryIndex = "memory.index"

	queryEmbeddingCacheCapacity = 256
	queryEmbeddingCacheTTL      = 5 * time.Minute
)

const chunkProjection = `record::id(id) AS id, org_id, workspace_id, project_id, memory_id,
	memory_key, revision_seq, revision_hash, chunk_index, text, token_estimate,
	embedding_status, type::string(created_at) AS created_at`

// Service implements retrieval indexing, search, and context packs.
type Service struct {
	s          *store.Store
	w          *events.Writer
	embedder   Embedder
	embedCache queryEmbeddingCache
}

// New returns a Service backed by s. A nil writer uses events.NewWriter().
func New(s *store.Store, w *events.Writer, embedder Embedder) *Service {
	if w == nil {
		w = events.NewWriter()
	}
	return &Service{s: s, w: w, embedder: embedder}
}

type queryEmbeddingCacheKey struct {
	embedderType string
	model        string
	dims         int
	query        string
}

type queryEmbeddingCacheEntry struct {
	key       queryEmbeddingCacheKey
	vec       []float64
	expiresAt time.Time
}

// queryEmbeddingCache is a bounded, TTL-expiring LRU cache for query
// embeddings. It is safe for concurrent use.
type queryEmbeddingCache struct {
	mu       sync.Mutex
	capacity int
	ttl      time.Duration
	entries  map[queryEmbeddingCacheKey]*list.Element
	order    *list.List
}

func (c *queryEmbeddingCache) initLocked() {
	if c.capacity <= 0 {
		c.capacity = queryEmbeddingCacheCapacity
	}
	if c.ttl <= 0 {
		c.ttl = queryEmbeddingCacheTTL
	}
	if c.entries == nil {
		c.entries = make(map[queryEmbeddingCacheKey]*list.Element, c.capacity)
	}
	if c.order == nil {
		c.order = list.New()
	}
}

func (c *queryEmbeddingCache) get(key queryEmbeddingCacheKey, now time.Time) ([]float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	el, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry := el.Value.(*queryEmbeddingCacheEntry)
	if !now.Before(entry.expiresAt) {
		c.order.Remove(el)
		delete(c.entries, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	return cloneVector(entry.vec), true
}

func (c *queryEmbeddingCache) put(key queryEmbeddingCacheKey, vec []float64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	expiresAt := now.Add(c.ttl)
	if el, ok := c.entries[key]; ok {
		entry := el.Value.(*queryEmbeddingCacheEntry)
		entry.vec = cloneVector(vec)
		entry.expiresAt = expiresAt
		c.order.MoveToFront(el)
		return
	}
	entry := &queryEmbeddingCacheEntry{key: key, vec: cloneVector(vec), expiresAt: expiresAt}
	el := c.order.PushFront(entry)
	c.entries[key] = el
	for c.order.Len() > c.capacity {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		evicted := back.Value.(*queryEmbeddingCacheEntry)
		delete(c.entries, evicted.key)
	}
}

func (s *Service) queryEmbeddingCacheKey(query string) queryEmbeddingCacheKey {
	return queryEmbeddingCacheKey{
		embedderType: fmt.Sprintf("%T", s.embedder),
		model:        s.embedder.Model(),
		dims:         s.embedder.Dimensions(),
		query:        query,
	}
}

func (s *Service) withTx(ctx context.Context, orgID string, fn func(tx *store.Tx) error) error {
	if s == nil || s.s == nil {
		return errors.New("retrieval: store is not configured")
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
			return fmt.Errorf("retrieval: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

func (s *Service) requireStore() (*store.Store, error) {
	if s == nil || s.s == nil {
		return nil, errors.New("retrieval: store is not configured")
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

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("retrieval: generate %s id: %w", prefix, err)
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
		return projectScope{}, fmt.Errorf("retrieval: read project: %w", err)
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
		return projectScope{}, fmt.Errorf("retrieval: read project: %w", err)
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

func floatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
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

func decodeChunk(row map[string]any) (Chunk, error) {
	revisionSeq, ok := intValue(row["revision_seq"])
	if !ok {
		return Chunk{}, fmt.Errorf("retrieval: decode chunk revision_seq: unexpected %T", row["revision_seq"])
	}
	chunkIndex, ok := intValue(row["chunk_index"])
	if !ok {
		return Chunk{}, fmt.Errorf("retrieval: decode chunk chunk_index: unexpected %T", row["chunk_index"])
	}
	tokenEstimate, ok := intValue(row["token_estimate"])
	if !ok {
		return Chunk{}, fmt.Errorf("retrieval: decode chunk token_estimate: unexpected %T", row["token_estimate"])
	}
	return Chunk{
		ID:              stringValue(row["id"]),
		OrgID:           stringValue(row["org_id"]),
		WorkspaceID:     stringValue(row["workspace_id"]),
		ProjectID:       stringValue(row["project_id"]),
		MemoryID:        stringValue(row["memory_id"]),
		MemoryKey:       stringValue(row["memory_key"]),
		RevisionSeq:     revisionSeq,
		RevisionHash:    stringValue(row["revision_hash"]),
		ChunkIndex:      chunkIndex,
		Text:            stringValue(row["text"]),
		TokenEstimate:   tokenEstimate,
		EmbeddingStatus: stringValue(row["embedding_status"]),
		CreatedAt:       stringValue(row["created_at"]),
	}, nil
}
