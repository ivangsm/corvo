package learning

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
	if len(name) > 40 {
		name = name[:40]
	}
	return fmt.Sprintf("corvo_learn_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

func newTestStore(t *testing.T, poolSize int) *store.Store {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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

func countRows(t *testing.T, s *store.Store, table, where string, vars map[string]any) int {
	t.Helper()
	query := `SELECT count() AS total FROM ` + table
	if where != "" {
		query += ` WHERE ` + where
	}
	query += ` GROUP ALL;`
	rows := requireRows(t, s, query, vars)
	if len(rows) == 0 {
		return 0
	}
	total, ok := intValue(rows[0]["total"])
	if !ok {
		t.Fatalf("count(%s) decode: %#v", table, rows[0])
	}
	return total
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

func requireAppCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error, got nil", code)
	}
	if !apperr.IsCode(err, code) {
		t.Fatalf("error = %v, want code %s", err, code)
	}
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

func metaFor(label string) events.Meta {
	return events.Meta{RequestID: "req_" + label, TraceID: "trace_" + label}
}

type fixture struct {
	s              *store.Store
	svc            *Service
	ctx            context.Context
	orgID          string
	wsID           string
	projectID      string
	otherProjectID string
	ws2ID          string
	ws2ProjectID   string
	otherOrgID     string
	otherWSID      string
	otherProj      string
	human          events.Actor
	reviewer       events.Actor
	member         events.Actor
	agent          events.Actor
	otherActor     events.Actor
	otherReviewer  events.Actor
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s := newTestStore(t, 8)
	ctx := testContext(t)
	f := &fixture{
		s:              s,
		svc:            New(s, events.NewWriter()),
		ctx:            ctx,
		orgID:          mustID(t, id.PrefixOrganization),
		wsID:           mustID(t, id.PrefixWorkspace),
		projectID:      mustID(t, id.PrefixProject),
		otherProjectID: mustID(t, id.PrefixProject),
		ws2ID:          mustID(t, id.PrefixWorkspace),
		ws2ProjectID:   mustID(t, id.PrefixProject),
		otherOrgID:     mustID(t, id.PrefixOrganization),
		otherWSID:      mustID(t, id.PrefixWorkspace),
		otherProj:      mustID(t, id.PrefixProject),
	}
	humanID := mustID(t, id.PrefixPrincipal)
	reviewerID := mustID(t, id.PrefixPrincipal)
	memberID := mustID(t, id.PrefixPrincipal)
	agentID := mustID(t, id.PrefixPrincipal)
	otherID := mustID(t, id.PrefixPrincipal)
	otherReviewerID := mustID(t, id.PrefixPrincipal)

	statements := []struct {
		sql  string
		vars map[string]any
	}{
		{`CREATE organization SET id = $id, name = 'Acme';`, map[string]any{"id": f.orgID}},
		{`CREATE workspace SET id = $id, org_id = $org_id, name = 'Core';`, map[string]any{"id": f.wsID, "org_id": f.orgID}},
		{`CREATE workspace SET id = $id, org_id = $org_id, name = 'Second';`, map[string]any{"id": f.ws2ID, "org_id": f.orgID}},
		{`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Corvo';`,
			map[string]any{"id": f.projectID, "org_id": f.orgID, "workspace_id": f.wsID}},
		{`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Other';`,
			map[string]any{"id": f.otherProjectID, "org_id": f.orgID, "workspace_id": f.wsID}},
		{`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'SecondProject';`,
			map[string]any{"id": f.ws2ProjectID, "org_id": f.orgID, "workspace_id": f.ws2ID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Ada', role = 'owner';`,
			map[string]any{"id": humanID, "org_id": f.orgID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Grace', role = 'admin';`,
			map[string]any{"id": reviewerID, "org_id": f.orgID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Mia', role = 'member';`,
			map[string]any{"id": memberID, "org_id": f.orgID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'agent', display_name = 'Scout', role = 'agent';`,
			map[string]any{"id": agentID, "org_id": f.orgID}},
		{`CREATE task SET id = 'tsk_feedback_target', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			workflow_id = 'wf_fixture', workflow_version = 1, title = 'Feedback target', status = 'todo',
			priority = 0, attempts = 0, created_by = $human_id;`,
			map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": humanID}},
		{`CREATE task SET id = 'tsk_mistake_1', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			workflow_id = 'wf_fixture', workflow_version = 1, title = 'Mistake target', status = 'todo',
			priority = 0, attempts = 0, created_by = $human_id;`,
			map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": humanID}},
		{`CREATE task SET id = 'tsk_validation', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			workflow_id = 'wf_fixture', workflow_version = 1, title = 'Validation target', status = 'todo',
			priority = 0, attempts = 0, created_by = $human_id;`,
			map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": humanID}},
		{`CREATE task SET id = 'tsk_rollback', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			workflow_id = 'wf_fixture', workflow_version = 1, title = 'Rollback target', status = 'todo',
			priority = 0, attempts = 0, created_by = $human_id;`,
			map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": humanID}},
		{`CREATE task SET id = 'tsk_other_project_target', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			workflow_id = 'wf_fixture', workflow_version = 1, title = 'Other project target', status = 'todo',
			priority = 0, attempts = 0, created_by = $human_id;`,
			map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.otherProjectID, "human_id": humanID}},
		{`CREATE organization SET id = $id, name = 'Other';`, map[string]any{"id": f.otherOrgID}},
		{`CREATE workspace SET id = $id, org_id = $org_id, name = 'OtherWS';`,
			map[string]any{"id": f.otherWSID, "org_id": f.otherOrgID}},
		{`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'OtherProj';`,
			map[string]any{"id": f.otherProj, "org_id": f.otherOrgID, "workspace_id": f.otherWSID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Other', role = 'admin';`,
			map[string]any{"id": otherID, "org_id": f.otherOrgID}},
		{`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Other Reviewer', role = 'admin';`,
			map[string]any{"id": otherReviewerID, "org_id": f.otherOrgID}},
	}
	for _, stmt := range statements {
		if err := s.Exec(ctx, stmt.sql, stmt.vars); err != nil {
			t.Fatalf("fixture exec failed: %v\nSQL: %s", err, stmt.sql)
		}
	}
	f.human = events.Actor{PrincipalID: humanID, OrgID: f.orgID, Kind: "human", Role: "owner"}
	f.reviewer = events.Actor{PrincipalID: reviewerID, OrgID: f.orgID, Kind: "human", Role: "admin"}
	f.member = events.Actor{PrincipalID: memberID, OrgID: f.orgID, Kind: "human", Role: "member"}
	f.agent = events.Actor{PrincipalID: agentID, OrgID: f.orgID, Kind: "agent", Role: "agent"}
	f.otherActor = events.Actor{PrincipalID: otherID, OrgID: f.otherOrgID, Kind: "human", Role: "admin"}
	f.otherReviewer = events.Actor{PrincipalID: otherReviewerID, OrgID: f.otherOrgID, Kind: "human", Role: "admin"}
	return f
}

func assertAuditAndOutboxClean(t *testing.T, s *store.Store, secrets []string) {
	t.Helper()
	queries := []struct {
		label string
		sql   string
		col   string
	}{
		{"audit_event", `SELECT metadata_json FROM audit_event;`, "metadata_json"},
		{"outbox_event", `SELECT payload_json FROM outbox_event;`, "payload_json"},
	}
	for _, q := range queries {
		rows := requireRows(t, s, q.sql, nil)
		for _, row := range rows {
			text := stringValue(row[q.col])
			for _, secret := range secrets {
				if secret != "" && strings.Contains(text, secret) {
					t.Fatalf("%s leaked secret %q: %s", q.label, secret, text)
				}
			}
		}
	}
}

func strPtr(value string) *string { return &value }
