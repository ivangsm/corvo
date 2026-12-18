package identity

import (
	"fmt"
	"sync"
	"testing"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestBootstrapSingleUseConcurrent(t *testing.T) {
	svc, s := newTestService(t, 8)
	ctx := testContext(t)

	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]BootstrapResult, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = svc.Bootstrap(ctx, events.Meta{RequestID: fmt.Sprintf("req_race_%d", idx)}, BootstrapInput{
				OrganizationName: fmt.Sprintf("Race Org %d", idx),
				OwnerDisplayName: "Race Owner",
				OwnerEmail:       fmt.Sprintf("race%d@example.com", idx),
			})
		}(i)
	}
	close(start)
	wg.Wait()

	successes := 0
	for i, err := range errs {
		if err == nil {
			successes++
			if results[i].Organization.ID == "" || results[i].Owner.Role != "owner" || results[i].Token.Plain == "" {
				t.Fatalf("winner result incomplete: %+v", results[i])
			}
			continue
		}
		if !apperr.IsCode(err, apperr.CodeConflict) {
			t.Fatalf("concurrent bootstrap[%d] error = %v, want conflict", i, err)
		}
	}
	if successes != 1 {
		t.Fatalf("bootstrap successes = %d, want 1", successes)
	}
	for table, want := range map[string]int{
		"organization": 1,
		"principal":    1,
		"api_token":    1,
		"audit_event":  1,
		"outbox_event": 1,
		"system_lock":  1,
	} {
		if got := countRows(t, s, table); got != want {
			t.Fatalf("%s rows after concurrent bootstrap = %d, want %d", table, got, want)
		}
	}

	beforeAudit := countRows(t, s, "audit_event")
	beforeOutbox := countRows(t, s, "outbox_event")
	if _, err := svc.Bootstrap(ctx, events.Meta{RequestID: "req_second"}, BootstrapInput{
		OrganizationName: "Second Org", OwnerDisplayName: "Second Owner", OwnerEmail: "second@example.com",
	}); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("second bootstrap error = %v, want conflict", err)
	}
	if countRows(t, s, "organization") != 1 || countRows(t, s, "principal") != 1 ||
		countRows(t, s, "api_token") != 1 || countRows(t, s, "audit_event") != beforeAudit ||
		countRows(t, s, "outbox_event") != beforeOutbox {
		t.Fatalf("rejected bootstrap mutated state")
	}
}

func TestAdministrativeOperationsRequireHumanAdminActor(t *testing.T) {
	svc, s := newTestService(t, 2)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "RBAC Org", "owner@example.com")
	orgID := boot.Organization.ID
	owner := actorFor(boot.Owner, "owner")
	ws, err := svc.CreateWorkspace(ctx, owner, metaFor("rbac_ws"), orgID, "Core")
	if err != nil {
		t.Fatalf("CreateWorkspace owner: %v", err)
	}
	project, err := svc.CreateProject(ctx, owner, metaFor("rbac_prj"), orgID, ws.ID, "Main", "")
	if err != nil {
		t.Fatalf("CreateProject owner: %v", err)
	}
	_ = project

	// Additional actor principals: human member and agent.
	memberID := mustID(t, "prn")
	agentID := mustID(t, "prn")
	if err := s.Exec(ctx, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Member', role = 'member', status = 'active';`,
		map[string]any{"id": memberID, "org_id": orgID}); err != nil {
		t.Fatalf("create member principal: %v", err)
	}
	if err := s.Exec(ctx, `CREATE principal SET id = $id, org_id = $org_id, kind = 'agent', display_name = 'Agent', role = 'agent', status = 'active';`,
		map[string]any{"id": agentID, "org_id": orgID}); err != nil {
		t.Fatalf("create agent principal: %v", err)
	}
	member := events.Actor{PrincipalID: memberID, OrgID: orgID, Kind: "human", Role: "member"}
	agent := events.Actor{PrincipalID: agentID, OrgID: orgID, Kind: "agent", Role: "agent"}

	for _, actor := range []events.Actor{member, agent} {
		if _, err := svc.CreateWorkspace(ctx, actor, metaFor("forbid_ws"), orgID, "Nope"); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("CreateWorkspace actor %+v error = %v, want forbidden", actor, err)
		}
		if _, err := svc.CreateProject(ctx, actor, metaFor("forbid_prj"), orgID, ws.ID, "Nope", ""); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("CreateProject actor %+v error = %v, want forbidden", actor, err)
		}
		if _, err := svc.CreateHumanPrincipal(ctx, actor, metaFor("forbid_human"), orgID, "Nope", "", ""); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("CreateHumanPrincipal actor %+v error = %v, want forbidden", actor, err)
		}
		if _, _, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("forbid_agent"), orgID, "Nope", "", agentmeta.AgentParameters{Provider: "p", Model: "m"}); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("CreateAgentPrincipal actor %+v error = %v, want forbidden", actor, err)
		}
		if _, err := svc.IssueToken(ctx, actor, metaFor("forbid_issue"), orgID, boot.Owner.ID, "nope", nil); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("IssueToken actor %+v error = %v, want forbidden", actor, err)
		}
		if err := svc.RevokeToken(ctx, actor, metaFor("forbid_revoke"), orgID, boot.Token.Token.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
			t.Fatalf("RevokeToken actor %+v error = %v, want forbidden", actor, err)
		}
	}

	// Admin role (not only owner) is accepted as administrative human.
	adminID := mustID(t, "prn")
	if err := s.Exec(ctx, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Admin', role = 'admin', status = 'active';`,
		map[string]any{"id": adminID, "org_id": orgID}); err != nil {
		t.Fatalf("create admin principal: %v", err)
	}
	admin := events.Actor{PrincipalID: adminID, OrgID: orgID, Kind: "human", Role: "admin"}
	if _, err := svc.CreateWorkspace(ctx, admin, metaFor("admin_ws"), orgID, "Admin WS"); err != nil {
		t.Fatalf("CreateWorkspace admin: %v", err)
	}
}

func TestNonAdminCanSelfRevokeOwnTokenOnly(t *testing.T) {
	svc, s := newTestService(t, 2)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Self Revoke Org", "owner@example.com")
	orgID := boot.Organization.ID
	owner := actorFor(boot.Owner, "owner")

	memberID := mustID(t, "prn")
	if err := s.Exec(ctx, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Member', role = 'member', status = 'active';`,
		map[string]any{"id": memberID, "org_id": orgID}); err != nil {
		t.Fatalf("create member principal: %v", err)
	}
	member := events.Actor{PrincipalID: memberID, OrgID: orgID, Kind: "human", Role: "member"}
	issued, err := svc.IssueToken(ctx, owner, metaFor("issue_member_token"), orgID, memberID, "member-session", nil)
	if err != nil {
		t.Fatalf("IssueToken member: %v", err)
	}
	if err := svc.RevokeToken(ctx, member, metaFor("forbid_other_revoke"), orgID, boot.Token.Token.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("non-admin RevokeToken other principal error = %v, want forbidden", err)
	}
	if err := svc.RevokeToken(ctx, member, metaFor("self_revoke"), orgID, issued.Token.ID); err != nil {
		t.Fatalf("self RevokeToken: %v", err)
	}
	if _, err := svc.AuthenticateToken(ctx, issued.Plain); !isUnauthenticated(err) {
		t.Fatalf("revoked own token AuthenticateToken error = %v, want unauthenticated", err)
	}
	rows := requireRows(t, s, `SELECT status, revoked_at FROM api_token WHERE record::id(id) = $id;`,
		map[string]any{"id": issued.Token.ID})
	if len(rows) != 1 || rows[0]["status"] != "revoked" || rows[0]["revoked_at"] == nil {
		t.Fatalf("self-revoked token row = %#v", rows)
	}
}
