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

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auth"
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
	ctx := testContext(t)
	res, err := svc.Bootstrap(ctx, events.Meta{RequestID: "req_bootstrap", TraceID: "trace_bootstrap"}, BootstrapInput{
		OrganizationName: orgName,
		OwnerDisplayName: "Owner " + orgName,
		OwnerEmail:       ownerEmail,
	})
	if err == nil {
		return res
	}
	if !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("Bootstrap(%s): %v", orgName, err)
	}
	// Bootstrap is single-use. For multi-tenant tests, provision the additional
	// organization directly so isolation fixtures do not violate the guard.
	return directBootstrapFixture(t, svc, orgName, ownerEmail)
}

func directBootstrapFixture(t *testing.T, svc *Service, orgName, ownerEmail string) BootstrapResult {
	t.Helper()
	if svc == nil || svc.s == nil {
		t.Fatalf("direct bootstrap fixture: store not configured")
	}
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	ownerID := mustID(t, id.PrefixPrincipal)
	tokenID := mustID(t, id.PrefixAPIToken)
	plain, tokenHash, tokenHint, err := auth.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if err := svc.s.Exec(ctx, `CREATE organization SET id = $id, name = $name;`,
		map[string]any{"id": orgID, "name": orgName}); err != nil {
		t.Fatalf("direct org create: %v", err)
	}
	if err := svc.s.Exec(ctx,
		`CREATE principal SET id = $id, org_id = $org_id, kind = 'human',
			display_name = $display_name, email = $email, role = 'owner', status = 'active';`,
		map[string]any{"id": ownerID, "org_id": orgID, "display_name": "Owner " + orgName, "email": ownerEmail}); err != nil {
		t.Fatalf("direct principal create: %v", err)
	}
	if err := svc.s.Exec(ctx,
		`CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id,
			token_hash = $token_hash, token_hint = $token_hint, label = 'bootstrap', status = 'active';`,
		map[string]any{"id": tokenID, "org_id": orgID, "principal_id": ownerID, "token_hash": tokenHash, "token_hint": tokenHint}); err != nil {
		t.Fatalf("direct token create: %v", err)
	}
	_ = ctx
	orgRows := requireRows(t, svc.s, `SELECT `+organizationProjection+` FROM organization WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": orgID})
	principalRows := requireRows(t, svc.s, `SELECT `+principalProjection+` FROM principal WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": ownerID})
	tokenRows := requireRows(t, svc.s, `SELECT `+tokenProjection+` FROM api_token WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": tokenID})
	if len(orgRows) != 1 || len(principalRows) != 1 || len(tokenRows) != 1 {
		t.Fatalf("direct bootstrap fixture rows missing: org=%d principal=%d token=%d", len(orgRows), len(principalRows), len(tokenRows))
	}
	org, err := decodeOrganization(orgRows[0])
	if err != nil {
		t.Fatalf("decode direct org: %v", err)
	}
	owner, err := decodePrincipal(principalRows[0])
	if err != nil {
		t.Fatalf("decode direct principal: %v", err)
	}
	tokenMeta, err := decodeToken(tokenRows[0])
	if err != nil {
		t.Fatalf("decode direct token: %v", err)
	}
	return BootstrapResult{Organization: org, Owner: owner, Token: IssuedToken{Plain: plain, Token: tokenMeta}}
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
