package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
)

const defaultTestSurrealURL = "ws://127.0.0.1:18000"

var testDBSeq atomic.Int64

func testSurrealURL() string {
	if value := strings.TrimSpace(os.Getenv("CORVO_TEST_SURREAL_URL")); value != "" {
		return value
	}
	return defaultTestSurrealURL
}

func requireTestServer(t *testing.T, rawURL string) {
	t.Helper()
	failOrSkip := func(format string, args ...any) {
		if strings.TrimSpace(os.Getenv("CORVO_TEST_REQUIRE_SURREAL")) == "1" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		failOrSkip("invalid test SurrealDB URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		failOrSkip("test SurrealDB server at %s is unreachable: %v", rawURL, err)
	}
	_ = conn.Close()
}

func uniqueDBName(testName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(testName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "_")
	if len(name) > 36 {
		name = name[:36]
	}
	return fmt.Sprintf("corvo_wrk_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

func newTestStore(t *testing.T, poolSize int) *store.Store {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := store.Open(ctx, store.Config{
		URL:       rawURL,
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  uniqueDBName(t.Name()),
		PoolSize:  poolSize,
	})
	if err != nil {
		t.Fatalf("Open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	return s
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func mustID(t *testing.T, prefix string) string {
	t.Helper()
	value, err := id.New(prefix)
	if err != nil {
		t.Fatalf("id.New(%s): %v", prefix, err)
	}
	return value
}

func requireRows(t *testing.T, s *store.Store, query string, vars map[string]any) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.Query(ctx, query, vars)
	rows, err := decodeRows(res, err)
	if err != nil {
		t.Fatalf("query failed: %v\nSQL: %s", err, query)
	}
	return rows
}

func requireExec(t *testing.T, s *store.Store, query string, vars map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := s.Exec(ctx, query, vars); err != nil {
		t.Fatalf("exec failed: %v\nSQL: %s", err, query)
	}
}

func countRows(t *testing.T, s *store.Store, table string) int {
	t.Helper()
	rows := requireRows(t, s, `SELECT count() AS total FROM `+table+` GROUP ALL;`, nil)
	if len(rows) == 0 {
		return 0
	}
	total, ok := intValue(rows[0]["total"])
	if !ok {
		t.Fatalf("count(%s) decode: %#v", table, rows[0])
	}
	return total
}

type fixture struct {
	OrgID       string
	WorkspaceID string
	ProjectID   string
	PrincipalID string
	Actor       events.Actor
	Memory      *memory.Service
	Retrieval   *retrieval.Service
	Store       *store.Store
}

func seedTenant(t *testing.T, s *store.Store) fixture {
	t.Helper()
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	projectID := mustID(t, id.PrefixProject)
	principalID := mustID(t, id.PrefixPrincipal)
	requireExec(t, s, `CREATE organization SET id = $id, name = 'Acme';`, map[string]any{"id": orgID})
	requireExec(t, s, `CREATE workspace SET id = $id, org_id = $org_id, name = 'Core';`,
		map[string]any{"id": wsID, "org_id": orgID})
	requireExec(t, s, `CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Corvo';`,
		map[string]any{"id": projectID, "org_id": orgID, "workspace_id": wsID})
	requireExec(t, s, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Ada', email = 'ada@example.com', role = 'owner';`,
		map[string]any{"id": principalID, "org_id": orgID})
	_ = ctx
	return fixture{
		OrgID:       orgID,
		WorkspaceID: wsID,
		ProjectID:   projectID,
		PrincipalID: principalID,
		Actor: events.Actor{
			PrincipalID: principalID,
			OrgID:       orgID,
			Kind:        "human",
			Role:        "owner",
		},
		Memory:    memory.New(s, events.NewWriter()),
		Retrieval: retrieval.New(s, events.NewWriter(), &fakeEmbedder{}),
		Store:     s,
	}
}

func (f fixture) newWorker(t *testing.T, ret *retrieval.Service, opts ...func(*Config)) *Worker {
	t.Helper()
	if ret == nil {
		ret = f.Retrieval
	}
	cfg := Config{
		Store:        f.Store,
		Memory:       f.Memory,
		Retrieval:    ret,
		PollInterval: 5 * time.Millisecond,
		BatchSize:    20,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	w, err := New(cfg)
	if err != nil {
		t.Fatalf("New worker: %v", err)
	}
	return w
}

func metaFor(label string) events.Meta {
	return events.Meta{RequestID: "req_" + label, TraceID: "trace_" + label}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func storeMemory(t *testing.T, ctx context.Context, f fixture, key, content string, parentHash *string) memory.StoreResult {
	t.Helper()
	res, err := f.Memory.Store(ctx, f.Actor, metaFor("store_"+strings.ReplaceAll(key, "/", "_")+"_"+fmt.Sprint(time.Now().UnixNano())), memory.StoreInput{
		OrgID:              f.OrgID,
		WorkspaceID:        f.WorkspaceID,
		ProjectID:          f.ProjectID,
		Key:                key,
		Content:            content,
		Digest:             digestOf(content),
		Rationale:          "test memory",
		AuthorPrincipalID:  f.PrincipalID,
		AuthorKind:         "human",
		ExpectedParentHash: parentHash,
	})
	if err != nil {
		t.Fatalf("store memory %s: %v", key, err)
	}
	return res
}

func archiveMemory(t *testing.T, ctx context.Context, f fixture, key, reason string) memory.Memory {
	t.Helper()
	mem, err := f.Memory.Archive(ctx, f.Actor, metaFor("archive_"+strings.ReplaceAll(key, "/", "_")+"_"+fmt.Sprint(time.Now().UnixNano())), f.OrgID, f.ProjectID, key, reason)
	if err != nil {
		t.Fatalf("archive memory %s: %v", key, err)
	}
	return mem
}

func restoreMemory(t *testing.T, ctx context.Context, f fixture, key string) memory.Memory {
	t.Helper()
	mem, err := f.Memory.Restore(ctx, f.Actor, metaFor("restore_"+strings.ReplaceAll(key, "/", "_")+"_"+fmt.Sprint(time.Now().UnixNano())), f.OrgID, f.ProjectID, key)
	if err != nil {
		t.Fatalf("restore memory %s: %v", key, err)
	}
	return mem
}

func appendOutboxEvent(t *testing.T, s *store.Store, orgID, eventType string, payload any) int {
	t.Helper()
	var payloadJSON string
	switch value := payload.(type) {
	case string:
		payloadJSON = value
	default:
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		payloadJSON = string(data)
	}
	rows := requireRows(t, s, `SELECT sequence FROM outbox_event WHERE org_id = $org_id ORDER BY sequence DESC LIMIT 1;`,
		map[string]any{"org_id": orgID})
	next := 1
	if len(rows) > 0 {
		last, ok := intValue(rows[0]["sequence"])
		if !ok {
			t.Fatalf("decode last sequence: %#v", rows[0])
		}
		next = last + 1
	}
	outboxID := mustID(t, id.PrefixOutboxEvent)
	requireExec(t, s,
		`CREATE outbox_event SET id = $id, org_id = $org_id, sequence = $sequence,
			event_type = $event_type, entity_type = 'memory', entity_id = 'test_entity',
			payload_json = $payload_json;`,
		map[string]any{
			"id":           outboxID,
			"org_id":       orgID,
			"sequence":     next,
			"event_type":   eventType,
			"payload_json": payloadJSON,
		})
	return next
}

func processUntilIdle(t *testing.T, w *Worker, ctx context.Context) Result {
	t.Helper()
	var total Result
	for i := 0; i < 30; i++ {
		res, err := w.ProcessOnce(ctx)
		if err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
		total.Orgs = res.Orgs
		total.EventsProcessed += res.EventsProcessed
		total.MemoriesIndexed += res.MemoriesIndexed
		total.MemoriesRemoved += res.MemoriesRemoved
		total.Skipped += res.Skipped
		total.Errors += res.Errors
		if res.EventsProcessed == 0 && res.Errors == 0 {
			return total
		}
	}
	t.Fatal("worker did not become idle within iteration bound")
	return total
}

func search(t *testing.T, ctx context.Context, f fixture, query string, mode retrieval.SearchMode) retrieval.SearchResult {
	t.Helper()
	res, err := f.Retrieval.Search(ctx, f.Actor, f.OrgID, f.ProjectID, retrieval.SearchRequest{
		OrgID:       f.OrgID,
		WorkspaceID: f.WorkspaceID,
		ProjectID:   f.ProjectID,
		Query:       query,
		Mode:        mode,
	})
	if err != nil {
		t.Fatalf("%s search %q: %v", mode, query, err)
	}
	return res
}

func hitContainsKey(hits []retrieval.SearchHit, key string) bool {
	for _, hit := range hits {
		if hit.MemoryKey == key {
			return true
		}
	}
	return false
}

type fakeEmbedder struct {
	model   string
	dims    int
	failErr error
	calls   atomic.Int64
}

func (e *fakeEmbedder) Dimensions() int {
	if e.dims == 0 {
		return retrieval.VectorDimensions
	}
	return e.dims
}

func (e *fakeEmbedder) Model() string {
	if e.model == "" {
		return "fake-worker-embed-v1"
	}
	return e.model
}

func (e *fakeEmbedder) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	e.calls.Add(1)
	if e.failErr != nil {
		return nil, e.failErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dims := e.Dimensions()
	out := make([][]float64, 0, len(texts))
	for _, text := range texts {
		vec := make([]float64, dims)
		for _, token := range tokenize(text) {
			h := fnv.New64a()
			_, _ = h.Write([]byte(token))
			idx := int(h.Sum64() % uint64(dims))
			vec[idx] += 1
		}
		normalizeVector(vec)
		out = append(out, vec)
	}
	return out, nil
}

func tokenize(text string) []string {
	var tokens []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			tokens = append(tokens, strings.ToLower(b.String()))
			b.Reset()
		}
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func normalizeVector(vec []float64) {
	var sum float64
	for _, v := range vec {
		sum += v * v
	}
	if sum == 0 {
		if len(vec) > 0 {
			vec[0] = 1
		}
		return
	}
	norm := math.Sqrt(sum)
	for i := range vec {
		vec[i] /= norm
	}
}

type failingEmbedder struct {
	err error
}

func (e *failingEmbedder) Dimensions() int { return retrieval.VectorDimensions }
func (e *failingEmbedder) Model() string   { return "failing-embed-v1" }
func (e *failingEmbedder) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	if e.err != nil {
		return nil, e.err
	}
	return nil, errors.New("embedding provider failed")
}
