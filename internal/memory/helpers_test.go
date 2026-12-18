package memory

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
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
	if len(name) > 48 {
		name = name[:48]
	}
	return fmt.Sprintf("corvo_mem_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

func newTestStore(t *testing.T, poolSize int) *store.Store {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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

func newTestService(t *testing.T, poolSize int) (*Service, *store.Store) {
	t.Helper()
	s := newTestStore(t, poolSize)
	return New(s, events.NewWriter()), s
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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

func requireTimestamp(t *testing.T, value, label string) time.Time {
	t.Helper()
	if value == "" {
		t.Fatalf("%s is empty", label)
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("%s = %q is not RFC3339: %v", label, value, err)
	}
	return parsed
}

type tenantFixture struct {
	OrgID       string
	WorkspaceID string
	ProjectID   string
	PrincipalID string
	Actor       events.Actor
}

func seedTenant(t *testing.T, s *store.Store) tenantFixture {
	t.Helper()
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	projectID := mustID(t, id.PrefixProject)
	principalID := mustID(t, id.PrefixPrincipal)
	if err := s.Exec(ctx,
		`CREATE organization SET id = $id, name = 'Acme';`,
		map[string]any{"id": orgID}); err != nil {
		t.Fatalf("seed organization: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE workspace SET id = $id, org_id = $org_id, name = 'Core';`,
		map[string]any{"id": wsID, "org_id": orgID}); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Corvo';`,
		map[string]any{"id": projectID, "org_id": orgID, "workspace_id": wsID}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Ada', email = 'ada@example.com', role = 'owner';`,
		map[string]any{"id": principalID, "org_id": orgID}); err != nil {
		t.Fatalf("seed principal: %v", err)
	}
	return tenantFixture{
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
	}
}

func addProject(t *testing.T, s *store.Store, orgID, workspaceID, name string) string {
	t.Helper()
	projectID := mustID(t, id.PrefixProject)
	ctx := testContext(t)
	if err := s.Exec(ctx,
		`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = $name;`,
		map[string]any{"id": projectID, "org_id": orgID, "workspace_id": workspaceID, "name": name}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	return projectID
}

func addWorkspace(t *testing.T, s *store.Store, orgID, name string) string {
	t.Helper()
	wsID := mustID(t, id.PrefixWorkspace)
	ctx := testContext(t)
	if err := s.Exec(ctx,
		`CREATE workspace SET id = $id, org_id = $org_id, name = $name;`,
		map[string]any{"id": wsID, "org_id": orgID, "name": name}); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	return wsID
}

func metaFor(label string) events.Meta {
	return events.Meta{RequestID: "req_" + label, TraceID: "trace_" + label}
}

func baseStoreInput(f tenantFixture, key, content, digest string) StoreInput {
	return StoreInput{
		OrgID:             f.OrgID,
		WorkspaceID:       f.WorkspaceID,
		ProjectID:         f.ProjectID,
		Key:               key,
		Content:           content,
		Digest:            digest,
		Rationale:         "initial rationale",
		AuthorPrincipalID: f.PrincipalID,
		AuthorKind:        "human",
	}
}

func strPtr(s string) *string { return &s }
