package auditview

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
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/memory"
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
	return fmt.Sprintf("corvo_auditview_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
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

type auditFixture struct {
	s       *store.Store
	view    *Service
	orgID   string
	wsID    string
	project string
	owner   events.Actor
	orgB    string
	actorB  events.Actor
}

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	s := newTestStore(t, 4)
	ctx := testContext(t)
	identitySvc := identity.New(s, events.NewWriter())
	memorySvc := memory.New(s, events.NewWriter())

	boot, err := identitySvc.Bootstrap(ctx, events.Meta{RequestID: "req_boot_a"}, identity.BootstrapInput{
		OrganizationName: "Audit Alpha",
		OwnerDisplayName: "Owner Alpha",
		OwnerEmail:       "alpha@example.com",
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	owner := events.Actor{
		PrincipalID: boot.Owner.ID,
		OrgID:       boot.Owner.OrgID,
		Kind:        boot.Owner.Kind,
		Role:        boot.Owner.Role,
	}
	ws, err := identitySvc.CreateWorkspace(ctx, owner, events.Meta{RequestID: "req_ws"}, boot.Owner.OrgID, "Core")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	project, err := identitySvc.CreateProject(ctx, owner, events.Meta{RequestID: "req_prj"}, boot.Owner.OrgID, ws.ID, "Main", "desc")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	for i, key := range []string{"first", "second"} {
		if _, err := memorySvc.Store(ctx, owner, events.Meta{RequestID: fmt.Sprintf("req_mem_%d", i)}, memory.StoreInput{
			OrgID:             boot.Owner.OrgID,
			WorkspaceID:       ws.ID,
			ProjectID:         project.ID,
			Key:               key,
			Content:           "content " + key,
			Digest:            "sha256:" + key,
			Rationale:         "seed",
			AuthorPrincipalID: owner.PrincipalID,
			AuthorKind:        owner.Kind,
		}); err != nil {
			t.Fatalf("Store memory %s: %v", key, err)
		}
	}

	// Bootstrap is single-use; create the second tenant directly for isolation.
	orgBID := mustID(t, id.PrefixOrganization)
	ownerBID := mustID(t, id.PrefixPrincipal)
	outboxBID := mustID(t, id.PrefixOutboxEvent)
	if err := s.Exec(ctx, `CREATE organization SET id = $id, name = 'Audit Beta';`, map[string]any{"id": orgBID}); err != nil {
		t.Fatalf("direct org B create: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Owner Beta', email = 'beta@example.com', role = 'owner', status = 'active';`,
		map[string]any{"id": ownerBID, "org_id": orgBID}); err != nil {
		t.Fatalf("direct principal B create: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE outbox_event SET id = $id, org_id = $org_id, sequence = 1, event_type = 'organization.bootstrap', entity_type = 'organization', entity_id = $org_id, payload_json = $payload;`,
		map[string]any{"id": outboxBID, "org_id": orgBID, "payload": fmt.Sprintf(`{"organization_id":%q,"owner_principal_id":%q}`, orgBID, ownerBID)}); err != nil {
		t.Fatalf("direct outbox B create: %v", err)
	}
	actorB := events.Actor{
		PrincipalID: ownerBID,
		OrgID:       orgBID,
		Kind:        "human",
		Role:        "owner",
	}

	return &auditFixture{
		s:       s,
		view:    New(s),
		orgID:   boot.Owner.OrgID,
		wsID:    ws.ID,
		project: project.ID,
		owner:   owner,
		orgB:    orgBID,
		actorB:  actorB,
	}
}

func TestProjectAuditPaginationIsolationAndVerify(t *testing.T) {
	f := newAuditFixture(t)
	ctx := testContext(t)

	page, err := f.view.ListProjectAuditEvents(ctx, f.owner, f.project, 0, 2)
	if err != nil {
		t.Fatalf("ListProjectAuditEvents first page: %v", err)
	}
	if len(page.Events) != 2 || !page.HasMore || page.NextAfterSeq != 2 {
		t.Fatalf("first page = len %d hasMore %v next %d: %+v", len(page.Events), page.HasMore, page.NextAfterSeq, page)
	}
	if page.Events[0].Action != "project.create" || page.Events[0].ChainSeq != 1 || page.Events[0].ChainID != "project:"+f.project {
		t.Fatalf("first event = %+v", page.Events[0])
	}
	if page.Events[1].Action != "memory.store" || page.Events[1].ChainSeq != 2 {
		t.Fatalf("second event = %+v", page.Events[1])
	}
	if page.Events[0].Hash == "" || page.Events[0].CreatedAt == "" {
		t.Fatalf("event missing hash/created_at: %+v", page.Events[0])
	}

	page2, err := f.view.ListProjectAuditEvents(ctx, f.owner, f.project, page.NextAfterSeq, 2)
	if err != nil {
		t.Fatalf("ListProjectAuditEvents second page: %v", err)
	}
	if len(page2.Events) != 1 || page2.HasMore || page2.NextAfterSeq != 3 {
		t.Fatalf("second page = len %d hasMore %v next %d: %+v", len(page2.Events), page2.HasMore, page2.NextAfterSeq, page2)
	}
	if page2.Events[0].ChainSeq != 3 || page2.Events[0].Action != "memory.store" {
		t.Fatalf("third event = %+v", page2.Events[0])
	}

	empty, err := f.view.ListProjectAuditEvents(ctx, f.owner, f.project, 3, 2)
	if err != nil {
		t.Fatalf("empty page: %v", err)
	}
	if empty.Events == nil || len(empty.Events) != 0 || empty.HasMore || empty.NextAfterSeq != 3 {
		t.Fatalf("empty page = %+v", empty)
	}

	if _, err := f.view.ListProjectAuditEvents(ctx, f.owner, f.project, -1, 2); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("negative after_seq error = %v, want invalid_argument", err)
	}
	if _, err := f.view.ListProjectAuditEvents(ctx, f.owner, "  ", 0, 2); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank project error = %v, want invalid_argument", err)
	}
	if _, err := f.view.ListProjectAuditEvents(ctx, f.owner, mustID(t, id.PrefixProject), 0, 2); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project error = %v, want not_found", err)
	}

	// Cross-organization isolation: org B cannot read or verify org A's project.
	if _, err := f.view.ListProjectAuditEvents(ctx, f.actorB, f.project, 0, 2); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org audit read error = %v, want not_found", err)
	}
	if _, err := f.view.VerifyProjectChain(ctx, f.actorB, f.project); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org verify error = %v, want not_found", err)
	}
	if _, err := f.view.ListProjectAuditEvents(ctx, events.Actor{}, f.project, 0, 2); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("empty actor audit read error = %v, want forbidden", err)
	}

	okResult, err := f.view.VerifyProjectChain(ctx, f.owner, f.project)
	if err != nil {
		t.Fatalf("VerifyProjectChain valid: %v", err)
	}
	if !okResult.Verified || okResult.ChainID != "project:"+f.project || okResult.Reason != "" {
		t.Fatalf("valid verify result = %+v", okResult)
	}

	if err := f.s.Exec(ctx, `UPDATE audit_event SET action = 'tampered' WHERE org_id = $org_id AND project_id = $project_id AND chain_seq = 2;`,
		map[string]any{"org_id": f.orgID, "project_id": f.project}); err != nil {
		t.Fatalf("tamper audit event: %v", err)
	}
	badResult, err := f.view.VerifyProjectChain(ctx, f.owner, f.project)
	if err != nil {
		t.Fatalf("VerifyProjectChain tampered: %v", err)
	}
	if badResult.Verified || badResult.Reason == "" {
		t.Fatalf("tampered verify result = %+v", badResult)
	}
}

func TestOutboxEventsNewestFirstFilterAndIsolation(t *testing.T) {
	f := newAuditFixture(t)
	ctx := testContext(t)

	eventsPage, err := f.view.ListOutboxEvents(ctx, f.owner, f.project, 50)
	if err != nil {
		t.Fatalf("ListOutboxEvents project: %v", err)
	}
	if len(eventsPage) != 3 {
		t.Fatalf("project outbox len = %d, want 3: %+v", len(eventsPage), eventsPage)
	}
	for i := 1; i < len(eventsPage); i++ {
		if eventsPage[i-1].Sequence <= eventsPage[i].Sequence {
			t.Fatalf("project outbox not newest-first: %+v", eventsPage)
		}
	}
	for _, ev := range eventsPage {
		if ev.OrgID != f.orgID || ev.ProjectID != f.project || ev.CreatedAt == "" || ev.EntityID == "" {
			t.Fatalf("project outbox event = %+v", ev)
		}
	}
	if eventsPage[0].EventType != "memory.stored" || eventsPage[len(eventsPage)-1].EventType != "project.created" {
		t.Fatalf("project outbox order = %+v", eventsPage)
	}

	limited, err := f.view.ListOutboxEvents(ctx, f.owner, f.project, 1)
	if err != nil || len(limited) != 1 || limited[0].Sequence != eventsPage[0].Sequence {
		t.Fatalf("limited outbox = %+v err=%v", limited, err)
	}

	orgEvents, err := f.view.ListOutboxEvents(ctx, f.owner, "", 50)
	if err != nil {
		t.Fatalf("ListOutboxEvents org: %v", err)
	}
	if len(orgEvents) != 5 || orgEvents[0].Sequence != eventsPage[0].Sequence || orgEvents[4].EventType != "organization.bootstrap" {
		t.Fatalf("org outbox = %+v", orgEvents)
	}
	for i := 1; i < len(orgEvents); i++ {
		if orgEvents[i-1].Sequence <= orgEvents[i].Sequence {
			t.Fatalf("org outbox not newest-first: %+v", orgEvents)
		}
	}

	otherEvents, err := f.view.ListOutboxEvents(ctx, f.actorB, "", 50)
	if err != nil {
		t.Fatalf("ListOutboxEvents other org: %v", err)
	}
	if len(otherEvents) != 1 || otherEvents[0].OrgID != f.orgB || otherEvents[0].EventType != "organization.bootstrap" {
		t.Fatalf("other org outbox = %+v", otherEvents)
	}
	if _, err := f.view.ListOutboxEvents(ctx, f.actorB, f.project, 50); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project outbox error = %v, want not_found", err)
	}
	if _, err := f.view.ListOutboxEvents(ctx, events.Actor{}, "", 50); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("empty actor outbox error = %v, want forbidden", err)
	}
}
