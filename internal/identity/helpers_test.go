package identity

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
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		t.Skipf("invalid test SurrealDB URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Skipf("test SurrealDB server at %s is unreachable: %v", rawURL, err)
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
	return fmt.Sprintf("corvo_identity_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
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

func requireOptionalTimestamp(t *testing.T, value *string, label string) time.Time {
	t.Helper()
	if value == nil {
		t.Fatalf("%s is nil", label)
	}
	return requireTimestamp(t, *value, label)
}

func bootstrapFixture(t *testing.T, svc *Service, orgName, ownerEmail string) BootstrapResult {
	t.Helper()
	res, err := svc.Bootstrap(testContext(t), events.Meta{RequestID: "req_bootstrap", TraceID: "trace_bootstrap"}, BootstrapInput{
		OrganizationName: orgName,
		OwnerDisplayName: "Owner " + orgName,
		OwnerEmail:       ownerEmail,
	})
	if err != nil {
		t.Fatalf("Bootstrap(%s): %v", orgName, err)
	}
	return res
}

func actorFor(principal Principal, role string) events.Actor {
	if role == "" {
		role = principal.Role
	}
	return events.Actor{
		PrincipalID: principal.ID,
		OrgID:       principal.OrgID,
		Kind:        principal.Kind,
		Role:        role,
	}
}

func metaFor(label string) events.Meta {
	return events.Meta{RequestID: "req_" + label, TraceID: "trace_" + label}
}
