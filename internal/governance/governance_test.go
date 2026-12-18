package governance

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func defaultContenders() []ConflictContender {
	return []ConflictContender{
		{Source: "memory:release-policy", Scope: "project", Author: "agent:scout", Consequence: "older memory says deploy on friday"},
		{Source: "instruction:release-policy", Scope: "project", Author: "human:ada", Consequence: "newer instruction says deploy on monday"},
	}
}

func baseConflict(f *fixture) OpenConflictInput {
	return OpenConflictInput{
		OrgID:                f.orgID,
		WorkspaceID:          f.wsID,
		ProjectID:            f.projectID,
		Kind:                 "instruction",
		Scope:                "project",
		Contenders:           defaultContenders(),
		RequesterPrincipalID: f.human.PrincipalID,
		RequesterKind:        "human",
		Automated:            false,
		PolicyFloorApplied:   "",
	}
}

func baseAction(f *fixture) RequestDestructiveInput {
	return RequestDestructiveInput{
		OrgID:                f.orgID,
		WorkspaceID:          f.wsID,
		ProjectID:            f.projectID,
		ActionType:           "file.delete",
		ActionDigest:         "sha256:abcdef0123456789",
		TargetType:           "file",
		TargetID:             "docs/legacy.md",
		TargetVersion:        "v3",
		RequesterPrincipalID: f.human.PrincipalID,
		RequesterKind:        "human",
		ExecutionMode:        "interactive",
		ModeSource:           "declared",
	}
}

func (f *fixture) openConflict(t *testing.T, in OpenConflictInput) ConflictRecord {
	t.Helper()
	rec, err := f.svc.OpenConflict(testContext(t), f.human, metaFor("open_conflict_"+in.Kind), in)
	if err != nil {
		t.Fatalf("OpenConflict: %v", err)
	}
	return rec
}

func (f *fixture) requestAction(t *testing.T, in RequestDestructiveInput) ConfirmationRecord {
	t.Helper()
	rec, err := f.svc.RequestDestructiveAction(testContext(t), f.human, metaFor("request_"+in.ActionType), in)
	if err != nil {
		t.Fatalf("RequestDestructiveAction: %v", err)
	}
	return rec
}

func TestConflictOpenResolveAndPolicyFloor(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	cases := []struct {
		name string
		mod  func(*OpenConflictInput)
		code apperr.Code
	}{
		{"bad kind", func(in *OpenConflictInput) { in.Kind = "fact" }, apperr.CodeInvalidArgument},
		{"bad scope", func(in *OpenConflictInput) { in.Scope = "global" }, apperr.CodeInvalidArgument},
		{"no contenders", func(in *OpenConflictInput) { in.Contenders = nil }, apperr.CodeInvalidArgument},
		{"contender missing source", func(in *OpenConflictInput) { in.Contenders[0].Source = " " }, apperr.CodeInvalidArgument},
		{"contender missing scope", func(in *OpenConflictInput) { in.Contenders[0].Scope = "" }, apperr.CodeInvalidArgument},
		{"contender missing author", func(in *OpenConflictInput) { in.Contenders[1].Author = "\t" }, apperr.CodeInvalidArgument},
		{"contender control char", func(in *OpenConflictInput) { in.Contenders[0].Consequence = "bad\x00" }, apperr.CodeInvalidArgument},
		{"org with workspace", func(in *OpenConflictInput) { in.Scope = "org" }, apperr.CodeInvalidArgument},
		{"workspace missing workspace", func(in *OpenConflictInput) { in.Scope = "workspace"; in.WorkspaceID = "" }, apperr.CodeInvalidArgument},
		{"workspace with project", func(in *OpenConflictInput) { in.Scope = "workspace" }, apperr.CodeInvalidArgument},
		{"project missing project", func(in *OpenConflictInput) { in.ProjectID = "" }, apperr.CodeInvalidArgument},
		{"workspace mismatch", func(in *OpenConflictInput) { in.WorkspaceID = f.ws2ID }, apperr.CodeNotFound},
		{"project cross-org", func(in *OpenConflictInput) { in.ProjectID = f.otherProject }, apperr.CodeNotFound},
		{"workspace cross-org", func(in *OpenConflictInput) { in.Scope = "workspace"; in.ProjectID = ""; in.WorkspaceID = f.otherWSID }, apperr.CodeNotFound},
		{"missing requester", func(in *OpenConflictInput) { in.RequesterPrincipalID = " " }, apperr.CodeInvalidArgument},
		{"missing requester kind", func(in *OpenConflictInput) { in.RequesterKind = "" }, apperr.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseConflict(f)
			tc.mod(&in)
			_, err := f.svc.OpenConflict(ctx, f.human, metaFor("bad_conflict_"+tc.name), in)
			requireAppCode(t, err, tc.code)
		})
	}
	t.Run("cross-org actor", func(t *testing.T) {
		in := baseConflict(f)
		_, err := f.svc.OpenConflict(ctx, f.otherActor, metaFor("conflict_cross_actor"), in)
		requireAppCode(t, err, apperr.CodeForbidden)
	})
	t.Run("missing organization", func(t *testing.T) {
		orgID := mustID(t, id.PrefixOrganization)
		actor := f.human
		actor.OrgID = orgID
		in := baseConflict(f)
		in.OrgID = orgID
		in.Scope = "org"
		in.WorkspaceID = ""
		in.ProjectID = ""
		_, err := f.svc.OpenConflict(ctx, actor, metaFor("conflict_missing_org"), in)
		requireAppCode(t, err, apperr.CodeNotFound)
	})
	if n := countRows(t, f.s, "conflict_record", "", nil); n != 0 {
		t.Fatalf("conflict rows after invalid opens = %d, want 0", n)
	}

	// Valid project-scoped open with deadline and automated flag.
	deadline := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	in := baseConflict(f)
	in.Automated = true
	in.Deadline = &deadline
	opened, err := f.svc.OpenConflict(ctx, f.human, metaFor("open_project_conflict"), in)
	if err != nil {
		t.Fatalf("OpenConflict valid: %v", err)
	}
	if opened.State != "open" || opened.Kind != "instruction" || opened.Scope != "project" ||
		opened.OrgID != f.orgID || opened.WorkspaceID == nil || *opened.WorkspaceID != f.wsID ||
		opened.ProjectID == nil || *opened.ProjectID != f.projectID ||
		!opened.Automated || opened.PolicyFloorApplied != "" ||
		opened.ResolutionActorPrincipalID != nil || opened.ResolutionReason != nil || opened.ResolvedAt != nil {
		t.Fatalf("opened conflict = %+v", opened)
	}
	if opened.RequesterPrincipalID != f.human.PrincipalID || opened.RequesterKind != "human" || len(opened.Contenders) != 2 ||
		opened.Contenders[0] != defaultContenders()[0] || opened.Contenders[1] != defaultContenders()[1] {
		t.Fatalf("opened conflict details = %+v", opened)
	}
	if opened.Deadline == nil {
		t.Fatalf("deadline missing")
	}
	dl, err := time.Parse(time.RFC3339Nano, *opened.Deadline)
	if err != nil || !dl.Equal(deadline) {
		t.Fatalf("deadline = %v, want %v (err %v)", dl, deadline, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, opened.CreatedAt); err != nil {
		t.Fatalf("created_at invalid: %v", err)
	}
	if _, err := time.Parse(time.RFC3339Nano, opened.UpdatedAt); err != nil {
		t.Fatalf("updated_at invalid: %v", err)
	}

	// Project scope without workspace resolves to the project workspace.
	projNoWS := baseConflict(f)
	projNoWS.WorkspaceID = ""
	projNoWS.Kind = "memory"
	projResolved, err := f.svc.OpenConflict(ctx, f.human, metaFor("open_project_nows"), projNoWS)
	if err != nil {
		t.Fatalf("OpenConflict project no ws: %v", err)
	}
	if projResolved.WorkspaceID == nil || *projResolved.WorkspaceID != f.wsID {
		t.Fatalf("project scope workspace = %+v", projResolved.WorkspaceID)
	}
	// Workspace scope rejects project, stores workspace only.
	wsIn := baseConflict(f)
	wsIn.Scope = "workspace"
	wsIn.ProjectID = ""
	wsIn.WorkspaceID = f.ws2ID
	wsIn.Kind = "feedback"
	wsConflict, err := f.svc.OpenConflict(ctx, f.human, metaFor("open_ws_conflict"), wsIn)
	if err != nil {
		t.Fatalf("OpenConflict workspace: %v", err)
	}
	if wsConflict.WorkspaceID == nil || *wsConflict.WorkspaceID != f.ws2ID || wsConflict.ProjectID != nil {
		t.Fatalf("workspace conflict = %+v", wsConflict)
	}
	// Org scope requires empty workspace/project.
	orgIn := baseConflict(f)
	orgIn.Scope = "org"
	orgIn.WorkspaceID = ""
	orgIn.ProjectID = ""
	orgIn.Kind = "policy"
	orgConflict, err := f.svc.OpenConflict(ctx, f.human, metaFor("open_org_conflict"), orgIn)
	if err != nil {
		t.Fatalf("OpenConflict org: %v", err)
	}
	if orgConflict.WorkspaceID != nil || orgConflict.ProjectID != nil {
		t.Fatalf("org conflict scope ids = %+v/%+v", orgConflict.WorkspaceID, orgConflict.ProjectID)
	}
	// Probing other org with an org-scoped open is not allowed for missing orgs.
	otherIn := baseConflict(f)
	otherIn.OrgID = f.otherOrgID
	otherIn.Scope = "org"
	otherIn.WorkspaceID = ""
	otherIn.ProjectID = ""
	otherIn.RequesterPrincipalID = f.otherActor.PrincipalID
	otherIn.RequesterKind = "human"
	otherOpened, err := f.svc.OpenConflict(ctx, f.otherActor, metaFor("other_org_conflict"), otherIn)
	if err != nil {
		t.Fatalf("OpenConflict other org: %v", err)
	}

	// Pending list: all for org, project filter, isolation, empty org.
	pending, err := f.svc.ListPendingConflicts(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListPendingConflicts all: %v", err)
	}
	if len(pending) != 4 {
		t.Fatalf("pending all = %d, want 4: %+v", len(pending), pending)
	}
	for i := 1; i < len(pending); i++ {
		if pending[i-1].CreatedAt > pending[i].CreatedAt {
			t.Fatalf("pending not ordered by created_at: %+v", pending)
		}
	}
	projectPending, err := f.svc.ListPendingConflicts(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListPendingConflicts project: %v", err)
	}
	if len(projectPending) != 2 {
		t.Fatalf("pending project = %d, want 2", len(projectPending))
	}
	for _, rec := range projectPending {
		if rec.ProjectID == nil || *rec.ProjectID != f.projectID {
			t.Fatalf("project filter leaked: %+v", rec)
		}
	}
	otherPending, err := f.svc.ListPendingConflicts(ctx, f.otherActor, f.otherOrgID, "")
	if err != nil {
		t.Fatalf("ListPendingConflicts other org: %v", err)
	}
	if len(otherPending) != 1 || otherPending[0].ID != otherOpened.ID {
		t.Fatalf("other org pending = %+v", otherPending)
	}
	emptyOrgID := mustID(t, id.PrefixOrganization)
	requireExec(t, f.s, `CREATE organization SET id = $id, name = 'Empty';`, map[string]any{"id": emptyOrgID})
	emptyPending, err := f.svc.ListPendingConflicts(ctx, events.Actor{OrgID: emptyOrgID}, emptyOrgID, "")
	if err != nil {
		t.Fatalf("ListPendingConflicts empty org: %v", err)
	}
	if emptyPending == nil || len(emptyPending) != 0 {
		t.Fatalf("empty org pending = %#v, want non-nil empty", emptyPending)
	}
	if _, err := f.svc.ListPendingConflicts(ctx, f.human, f.orgID, f.otherProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project filter error = %v, want not_found", err)
	}
	if _, err := f.svc.ListPendingConflicts(ctx, f.otherActor, f.orgID, ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org list error = %v, want forbidden", err)
	}
	if _, err := f.svc.ListPendingConflicts(ctx, f.human, f.orgID, f.project2ID); err != nil {
		t.Fatalf("ListPendingConflicts empty project2: %v", err)
	}

	// Resolve validation.
	badResolve := func(mod func(*ResolveConflictInput)) error {
		rin := ResolveConflictInput{OrgID: f.orgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.human.PrincipalID, ResolutionReason: "user picked instruction", State: "resolved_by_user"}
		mod(&rin)
		_, err := f.svc.ResolveConflict(ctx, f.human, metaFor("bad_resolve"), rin)
		return err
	}
	requireAppCode(t, badResolve(func(in *ResolveConflictInput) { in.State = "open" }), apperr.CodeInvalidArgument)
	requireAppCode(t, badResolve(func(in *ResolveConflictInput) { in.ResolutionReason = "  " }), apperr.CodeInvalidArgument)
	requireAppCode(t, badResolve(func(in *ResolveConflictInput) { in.ResolutionActorPrincipalID = "" }), apperr.CodeInvalidArgument)
	requireAppCode(t, badResolve(func(in *ResolveConflictInput) { in.ConflictID = "" }), apperr.CodeInvalidArgument)
	requireAppCode(t, badResolve(func(in *ResolveConflictInput) { in.ConflictID = mustID(t, id.PrefixConflict) }), apperr.CodeNotFound)
	// Agent cannot resolve as user.
	_, err = f.svc.ResolveConflict(ctx, f.agent, metaFor("resolve_agent_user"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.agent.PrincipalID, ResolutionReason: "agent tries", State: "resolved_by_user",
	})
	requireAppCode(t, err, apperr.CodeForbidden)

	// A different administrative human resolves as user (requester cannot self-resolve).
	resolved, err := f.svc.ResolveConflict(ctx, f.reviewer, metaFor("resolve_user"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID, ResolutionReason: "instruction is newer and explicit", State: "resolved_by_user",
	})
	if err != nil {
		t.Fatalf("ResolveConflict user: %v", err)
	}
	if resolved.State != "resolved_by_user" || resolved.ResolutionActorPrincipalID == nil || *resolved.ResolutionActorPrincipalID != f.reviewer.PrincipalID ||
		resolved.ResolutionReason == nil || *resolved.ResolutionReason != "instruction is newer and explicit" || resolved.ResolvedAt == nil {
		t.Fatalf("resolved conflict = %+v", resolved)
	}
	if _, err := time.Parse(time.RFC3339Nano, *resolved.ResolvedAt); err != nil {
		t.Fatalf("resolved_at invalid: %v", err)
	}
	// Terminal conflict rejects any resolution.
	_, err = f.svc.ResolveConflict(ctx, f.human, metaFor("resolve_again"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.human.PrincipalID, ResolutionReason: "again", State: "resolved_by_user",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	// Cross-tenant actor and other org cannot see it.
	_, err = f.svc.ResolveConflict(ctx, f.otherActor, metaFor("resolve_cross_actor"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.otherActor.PrincipalID, ResolutionReason: "r", State: "resolved_by_user",
	})
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ResolveConflict(ctx, f.otherActor, metaFor("resolve_other_org"), ResolveConflictInput{
		OrgID: f.otherOrgID, ConflictID: opened.ID, ResolutionActorPrincipalID: f.otherActor.PrincipalID, ResolutionReason: "r", State: "resolved_by_user",
	})
	requireAppCode(t, err, apperr.CodeNotFound)

	pending, err = f.svc.ListPendingConflicts(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListPendingConflicts after resolve: %v", err)
	}
	if len(pending) != 3 {
		t.Fatalf("pending after resolve = %d, want 3", len(pending))
	}
	for _, rec := range pending {
		if rec.ID == opened.ID {
			t.Fatalf("resolved conflict still pending")
		}
	}

	// Policy floor prevents requester fallback.
	floorIn := baseConflict(f)
	floorIn.PolicyFloorApplied = "org.security.v1"
	floorConflict := f.openConflict(t, floorIn)
	_, err = f.svc.ResolveConflict(ctx, f.human, metaFor("resolve_floor_auto"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: floorConflict.ID, ResolutionActorPrincipalID: f.human.PrincipalID, ResolutionReason: "requester fallback", State: "auto_resolved_requester",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if ae, ok := apperr.As(err); !ok || ae.Details["policy_floor_applied"] != "org.security.v1" {
		t.Fatalf("policy floor conflict details = %+v", ae)
	}
	stillOpen, err := f.svc.ListPendingConflicts(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListPendingConflicts floor: %v", err)
	}
	foundOpen := false
	for _, rec := range stillOpen {
		if rec.ID == floorConflict.ID && rec.State == "open" && rec.ResolutionActorPrincipalID == nil {
			foundOpen = true
		}
	}
	if !foundOpen {
		t.Fatalf("policy-floor conflict was mutated after rejected resolution: %+v", stillOpen)
	}
	// Expired blocked is allowed even with a policy floor.
	blocked, err := f.svc.ResolveConflict(ctx, f.agent, metaFor("resolve_expired_blocked"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: floorConflict.ID, ResolutionActorPrincipalID: f.agent.PrincipalID, ResolutionReason: "deadline elapsed; blocked", State: "expired_blocked",
	})
	if err != nil {
		t.Fatalf("ResolveConflict expired_blocked: %v", err)
	}
	if blocked.State != "expired_blocked" || blocked.ResolvedAt == nil {
		t.Fatalf("expired_blocked conflict = %+v", blocked)
	}

	// Policy floor "none" and empty floor allow requester fallback.
	noneIn := baseConflict(f)
	noneIn.PolicyFloorApplied = "none"
	noneConflict := f.openConflict(t, noneIn)
	auto, err := f.svc.ResolveConflict(ctx, f.human, metaFor("resolve_auto_none"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: noneConflict.ID, ResolutionActorPrincipalID: f.human.PrincipalID, ResolutionReason: "no human available; requester instruction wins", State: "auto_resolved_requester",
	})
	if err != nil {
		t.Fatalf("ResolveConflict auto (none floor): %v", err)
	}
	if auto.State != "auto_resolved_requester" || auto.ResolutionActorPrincipalID == nil || *auto.ResolutionActorPrincipalID != f.human.PrincipalID {
		t.Fatalf("auto resolved conflict = %+v", auto)
	}
	emptyIn := baseConflict(f)
	emptyConflict := f.openConflict(t, emptyIn)
	emptyAuto, err := f.svc.ResolveConflict(ctx, f.human, metaFor("resolve_auto_empty"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: emptyConflict.ID, ResolutionActorPrincipalID: f.human.PrincipalID, ResolutionReason: "automated run; fallback to requester", State: "auto_resolved_requester",
	})
	if err != nil {
		t.Fatalf("ResolveConflict auto (empty floor): %v", err)
	}
	if emptyAuto.State != "auto_resolved_requester" {
		t.Fatalf("empty floor auto conflict = %+v", emptyAuto)
	}
}

func TestConfirmationBlockingModesAndDecisions(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	cases := []struct {
		name string
		mod  func(*RequestDestructiveInput)
		code apperr.Code
	}{
		{"blank action type", func(in *RequestDestructiveInput) { in.ActionType = " " }, apperr.CodeInvalidArgument},
		{"blank digest", func(in *RequestDestructiveInput) { in.ActionDigest = "" }, apperr.CodeInvalidArgument},
		{"blank target type", func(in *RequestDestructiveInput) { in.TargetType = "" }, apperr.CodeInvalidArgument},
		{"blank target id", func(in *RequestDestructiveInput) { in.TargetID = " " }, apperr.CodeInvalidArgument},
		{"blank requester", func(in *RequestDestructiveInput) { in.RequesterPrincipalID = "" }, apperr.CodeInvalidArgument},
		{"blank requester kind", func(in *RequestDestructiveInput) { in.RequesterKind = "" }, apperr.CodeInvalidArgument},
		{"control in action type", func(in *RequestDestructiveInput) { in.ActionType = "bad\x00type" }, apperr.CodeInvalidArgument},
		{"bad mode source", func(in *RequestDestructiveInput) { in.ModeSource = "guessed" }, apperr.CodeInvalidArgument},
		{"project cross-org", func(in *RequestDestructiveInput) { in.ProjectID = f.otherProject }, apperr.CodeNotFound},
		{"workspace mismatch", func(in *RequestDestructiveInput) { in.WorkspaceID = f.ws2ID }, apperr.CodeNotFound},
		{"workspace cross-org", func(in *RequestDestructiveInput) { in.WorkspaceID = f.otherWSID; in.ProjectID = "" }, apperr.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseAction(f)
			tc.mod(&in)
			_, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("bad_request_"+tc.name), in)
			requireAppCode(t, err, tc.code)
		})
	}
	t.Run("cross-org actor", func(t *testing.T) {
		in := baseAction(f)
		_, err := f.svc.RequestDestructiveAction(ctx, f.otherActor, metaFor("request_cross_actor"), in)
		requireAppCode(t, err, apperr.CodeForbidden)
	})
	if n := countRows(t, f.s, "confirmation_record", "", nil); n != 0 {
		t.Fatalf("confirmation rows after invalid requests = %d, want 0", n)
	}

	// Interactive request: blocking, awaiting_confirmation, no review state.
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	in := baseAction(f)
	in.ModeSource = ""
	in.ExpiresAt = &expires
	blocking, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("request_interactive"), in)
	if err != nil {
		t.Fatalf("Request interactive: %v", err)
	}
	if blocking.ExecutionMode != "interactive" || blocking.ModeSource != "verified" || !blocking.RequiresBlocking ||
		blocking.State != "awaiting_confirmation" || blocking.ReviewState != nil || blocking.ApproverPrincipalID != nil ||
		blocking.DecidedAt != nil || blocking.ReviewActorPrincipalID != nil || blocking.ReviewNotes != nil {
		t.Fatalf("blocking record = %+v", blocking)
	}
	if blocking.OrgID != f.orgID || blocking.WorkspaceID == nil || *blocking.WorkspaceID != f.wsID || blocking.ProjectID == nil || *blocking.ProjectID != f.projectID ||
		blocking.ActionType != "file.delete" || blocking.ActionDigest != "sha256:abcdef0123456789" ||
		blocking.TargetType != "file" || blocking.TargetID != "docs/legacy.md" || blocking.TargetVersion != "v3" ||
		blocking.RequesterPrincipalID != f.human.PrincipalID || blocking.RequesterKind != "human" {
		t.Fatalf("blocking record details = %+v", blocking)
	}
	if blocking.ExpiresAt == nil {
		t.Fatalf("blocking expires_at missing")
	}
	if exp, err := time.Parse(time.RFC3339Nano, *blocking.ExpiresAt); err != nil || !exp.Equal(expires) {
		t.Fatalf("blocking expires_at = %v, want %v (err %v)", exp, expires, err)
	}

	// Execution mode is derived from persisted actor state, never client input.
	// Human actors are always interactive/verified even when the client claims
	// auto/turbo. Agent actors use their persisted agent_profile execution_mode
	// with mode_source=verified; missing profile/mode is unknown/declared and
	// therefore blocking.
	manualIn := baseAction(f)
	manualIn.ExecutionMode = " TURBO "
	manualIn.ModeSource = "declared"
	manual, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("request_manual"), manualIn)
	if err != nil {
		t.Fatalf("Request manual: %v", err)
	}
	if manual.ExecutionMode != "interactive" || manual.ModeSource != "verified" || !manual.RequiresBlocking || manual.State != "awaiting_confirmation" || manual.ExpiresAt != nil {
		t.Fatalf("human mode record = %+v", manual)
	}
	unknownIn := baseAction(f)
	unknownIn.RequesterPrincipalID = f.unknownAgent.PrincipalID
	unknownIn.RequesterKind = "agent"
	unknownIn.ExecutionMode = "turbo"
	unknownIn.ModeSource = "verified"
	unknown, err := f.svc.RequestDestructiveAction(ctx, f.unknownAgent, metaFor("request_unknown"), unknownIn)
	if err != nil {
		t.Fatalf("Request unknown profile mode: %v", err)
	}
	if unknown.ExecutionMode != "unknown" || unknown.ModeSource != "declared" || !unknown.RequiresBlocking || unknown.State != "awaiting_confirmation" {
		t.Fatalf("unknown mode record = %+v", unknown)
	}
	autoIn := baseAction(f)
	autoIn.RequesterPrincipalID = f.autoAgent.PrincipalID
	autoIn.RequesterKind = "agent"
	autoIn.ExecutionMode = "interactive"
	autoIn.ModeSource = "declared"
	auto, err := f.svc.RequestDestructiveAction(ctx, f.autoAgent, metaFor("request_auto"), autoIn)
	if err != nil {
		t.Fatalf("Request auto: %v", err)
	}
	if auto.ExecutionMode != "auto" || auto.ModeSource != "verified" || auto.RequiresBlocking ||
		auto.State != "recorded_for_review" || auto.ReviewState == nil || *auto.ReviewState != "pending_review" || auto.ApproverPrincipalID != nil {
		t.Fatalf("auto record = %+v", auto)
	}
	turboIn := baseAction(f)
	turboIn.RequesterPrincipalID = f.agent.PrincipalID
	turboIn.RequesterKind = "agent"
	turboIn.ExecutionMode = "manual"
	turboIn.ModeSource = "declared"
	turboIn.TargetVersion = ""
	turbo, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("request_turbo"), turboIn)
	if err != nil {
		t.Fatalf("Request turbo: %v", err)
	}
	if turbo.ExecutionMode != "turbo" || turbo.ModeSource != "verified" || turbo.RequiresBlocking ||
		turbo.State != "recorded_for_review" || turbo.ReviewState == nil || *turbo.ReviewState != "pending_review" || turbo.TargetVersion != "" {
		t.Fatalf("turbo record = %+v", turbo)
	}

	// Self-approval rejected.
	_, err = f.svc.DecideConfirmation(ctx, f.agent, metaFor("self_decide"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: f.agent.PrincipalID, Approve: true, Reason: "self",
	})
	requireAppCode(t, err, apperr.CodeForbidden)
	// Still awaiting after rejected self-approval.
	rows := requireRows(t, f.s, `SELECT state, approver_principal_id FROM confirmation_record WHERE record::id(id) = $id;`, map[string]any{"id": blocking.ID})
	if len(rows) != 1 || rows[0]["state"] != "awaiting_confirmation" || rows[0]["approver_principal_id"] != nil {
		t.Fatalf("record mutated by self-approval: %#v", rows)
	}

	// Approve.
	approved, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_approve"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true, Reason: "verified target and digest",
	})
	if err != nil {
		t.Fatalf("Decide approve: %v", err)
	}
	if approved.State != "approved" || approved.RequiresBlocking != true || approved.ApproverPrincipalID == nil ||
		*approved.ApproverPrincipalID != f.reviewer.PrincipalID || approved.DecidedAt == nil {
		t.Fatalf("approved record = %+v", approved)
	}
	if _, err := time.Parse(time.RFC3339Nano, *approved.DecidedAt); err != nil {
		t.Fatalf("decided_at invalid: %v", err)
	}
	// Terminal record rejects further decisions.
	_, err = f.svc.DecideConfirmation(ctx, f.human, metaFor("decide_again"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: f.human.PrincipalID, Approve: false, Reason: "changed mind",
	})
	requireAppCode(t, err, apperr.CodeConflict)

	// Deny requires reason.
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_deny_no_reason"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: manual.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: false, Reason: "   ",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	denied, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_deny"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: manual.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: false, Reason: "target is still referenced",
	})
	if err != nil {
		t.Fatalf("Decide deny: %v", err)
	}
	if denied.State != "denied" || denied.ApproverPrincipalID == nil || *denied.ApproverPrincipalID != f.reviewer.PrincipalID || denied.DecidedAt == nil {
		t.Fatalf("denied record = %+v", denied)
	}
	// Decision on non-blocking recorded action conflicts.
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_recorded"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: auto.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true, Reason: "not blocking",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	// Missing / cross-tenant decisions.
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_missing"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: mustID(t, id.PrefixConfirmation), ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true,
	})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.DecideConfirmation(ctx, f.otherActor, metaFor("decide_cross_actor"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: unknown.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true,
	})
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.DecideConfirmation(ctx, f.otherActor, metaFor("decide_other_org"), DecideConfirmationInput{
		OrgID: f.otherOrgID, ConfirmationID: unknown.ID, ApproverPrincipalID: f.otherActor.PrincipalID, Approve: true,
	})
	requireAppCode(t, err, apperr.CodeNotFound)

	// Expired confirmation: decision conflicts and records state expired.
	expiredIn := baseAction(f)
	expiredIn.ModeSource = "verified"
	past := time.Now().UTC().Add(-time.Minute)
	expiredIn.ExpiresAt = &past
	expiredReq, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("request_expired"), expiredIn)
	if err != nil {
		t.Fatalf("Request expired: %v", err)
	}
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_expired"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: expiredReq.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	expRows := requireRows(t, f.s, `SELECT state, approver_principal_id, decided_at FROM confirmation_record WHERE record::id(id) = $id;`, map[string]any{"id": expiredReq.ID})
	if len(expRows) != 1 || expRows[0]["state"] != "expired" || expRows[0]["approver_principal_id"] != nil || expRows[0]["decided_at"] != nil {
		t.Fatalf("expired record = %#v", expRows)
	}
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_expired_again"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: expiredReq.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true,
	})
	requireAppCode(t, err, apperr.CodeConflict)

	// Review queue: project1 (auto), project2, and workspace-only recorded actions.
	project2In := baseAction(f)
	project2In.ProjectID = f.project2ID
	project2In.RequesterPrincipalID = f.agent.PrincipalID
	project2In.RequesterKind = "agent"
	project2Rec, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("request_project2_turbo"), project2In)
	if err != nil {
		t.Fatalf("Request project2 turbo: %v", err)
	}
	wsOnlyIn := baseAction(f)
	wsOnlyIn.ProjectID = ""
	wsOnlyIn.WorkspaceID = f.ws2ID
	wsOnlyIn.RequesterPrincipalID = f.autoAgent.PrincipalID
	wsOnlyIn.RequesterKind = "agent"
	wsOnlyRec, err := f.svc.RequestDestructiveAction(ctx, f.autoAgent, metaFor("request_ws_auto"), wsOnlyIn)
	if err != nil {
		t.Fatalf("Request workspace auto: %v", err)
	}
	if wsOnlyRec.WorkspaceID == nil || *wsOnlyRec.WorkspaceID != f.ws2ID || wsOnlyRec.ProjectID != nil {
		t.Fatalf("workspace-only confirmation scope = %+v/%+v", wsOnlyRec.WorkspaceID, wsOnlyRec.ProjectID)
	}

	queueAll, err := f.svc.ListReviewQueue(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListReviewQueue all: %v", err)
	}
	if len(queueAll) != 4 {
		t.Fatalf("review queue all = %d, want 4: %+v", len(queueAll), queueAll)
	}
	queueProject, err := f.svc.ListReviewQueue(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListReviewQueue project: %v", err)
	}
	if len(queueProject) != 2 {
		t.Fatalf("review queue project = %+v, want auto and turbo", queueProject)
	}
	projectQueueIDs := map[string]bool{}
	for _, rec := range queueProject {
		projectQueueIDs[rec.ID] = true
	}
	if !projectQueueIDs[auto.ID] || !projectQueueIDs[turbo.ID] {
		t.Fatalf("review queue project = %+v, want %s and %s", queueProject, auto.ID, turbo.ID)
	}
	queueNone, err := f.svc.ListReviewQueue(ctx, f.human, f.orgID, f.project3ID)
	if err != nil {
		t.Fatalf("ListReviewQueue empty project: %v", err)
	}
	if queueNone == nil || len(queueNone) != 0 {
		t.Fatalf("empty project review queue = %#v, want non-nil empty", queueNone)
	}
	if _, err := f.svc.ListReviewQueue(ctx, f.human, f.orgID, f.otherProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project review queue error = %v, want not_found", err)
	}
	if _, err := f.svc.ListReviewQueue(ctx, f.otherActor, f.orgID, ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org review queue error = %v, want forbidden", err)
	}
	// Blocking confirmations never enter the review queue.
	for _, rec := range queueAll {
		if rec.ID == blocking.ID || rec.ID == manual.ID || rec.ID == unknown.ID || rec.RequiresBlocking {
			t.Fatalf("blocking confirmation leaked into review queue: %+v", rec)
		}
	}

	// Review validations.
	_, err = f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_blocking"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "not reviewable",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_missing"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: mustID(t, id.PrefixConfirmation), ReviewerPrincipalID: f.reviewer.PrincipalID,
	})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ReviewRecordedAction(ctx, f.otherActor, metaFor("review_cross_actor"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: auto.ID, ReviewerPrincipalID: f.reviewer.PrincipalID,
	})
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ReviewRecordedAction(ctx, f.otherActor, metaFor("review_other_org"), ReviewConfirmationInput{
		OrgID: f.otherOrgID, ConfirmationID: auto.ID, ReviewerPrincipalID: f.otherActor.PrincipalID,
	})
	requireAppCode(t, err, apperr.CodeNotFound)

	reviewed, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_auto"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: auto.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "inspected digest; benign",
	})
	if err != nil {
		t.Fatalf("Review auto: %v", err)
	}
	if reviewed.State != "reviewed" || reviewed.ReviewState == nil || *reviewed.ReviewState != "reviewed" ||
		reviewed.ReviewActorPrincipalID == nil || *reviewed.ReviewActorPrincipalID != f.reviewer.PrincipalID ||
		reviewed.ReviewNotes == nil || *reviewed.ReviewNotes != "inspected digest; benign" || reviewed.ApproverPrincipalID != nil {
		t.Fatalf("reviewed record = %+v", reviewed)
	}
	_, err = f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_again"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: auto.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "again",
	})
	requireAppCode(t, err, apperr.CodeConflict)

	// Review with blank notes succeeds and stores nil notes.
	blankNotes, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_blank_notes"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: project2Rec.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "   ",
	})
	if err != nil {
		t.Fatalf("Review blank notes: %v", err)
	}
	if blankNotes.State != "reviewed" || blankNotes.ReviewState == nil || *blankNotes.ReviewState != "reviewed" || blankNotes.ReviewNotes != nil {
		t.Fatalf("blank notes reviewed record = %+v", blankNotes)
	}
	if _, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("review_turbo"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: turbo.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "checked turbo action",
	}); err != nil {
		t.Fatalf("Review turbo: %v", err)
	}

	queueAfter, err := f.svc.ListReviewQueue(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListReviewQueue after reviews: %v", err)
	}
	if len(queueAfter) != 1 || queueAfter[0].ID != wsOnlyRec.ID {
		t.Fatalf("review queue after reviews = %+v, want only %s", queueAfter, wsOnlyRec.ID)
	}
}

func TestGovernanceAuditOutboxRollbackAndIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	// Project-scoped conflict open + resolve.
	conflictIn := baseConflict(f)
	conflictIn.Deadline = timePtr(time.Now().UTC().Add(time.Hour))
	conflict := f.openConflict(t, conflictIn)
	if _, err := f.svc.ResolveConflict(ctx, f.reviewer, metaFor("audit_conflict_resolve"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: conflict.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID, ResolutionReason: "human choice", State: "resolved_by_user",
	}); err != nil {
		t.Fatalf("resolve conflict: %v", err)
	}

	// Blocking confirmation request + approve.
	blockingIn := baseAction(f)
	blocking, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("audit_request_blocking"), blockingIn)
	if err != nil {
		t.Fatalf("request blocking: %v", err)
	}
	if _, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("audit_decide"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true, Reason: "looks right",
	}); err != nil {
		t.Fatalf("decide: %v", err)
	}

	// Non-blocking confirmation request + review.
	turboIn := baseAction(f)
	turboIn.RequesterPrincipalID = f.agent.PrincipalID
	turboIn.RequesterKind = "agent"
	turbo, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("audit_request_turbo"), turboIn)
	if err != nil {
		t.Fatalf("request turbo: %v", err)
	}
	if _, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("audit_review"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: turbo.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "reviewed after the fact",
	}); err != nil {
		t.Fatalf("review: %v", err)
	}

	wantAudit := []string{"conflict.open", "conflict.resolve", "confirmation.request", "confirmation.decide", "confirmation.request", "confirmation.review"}
	auditRows := requireRows(t, f.s,
		`SELECT action, resource_type, resource_id, chain_id, outcome, metadata_json
		FROM audit_event WHERE project_id = $project_id ORDER BY chain_seq ASC;`,
		map[string]any{"project_id": f.projectID})
	if len(auditRows) != len(wantAudit) {
		t.Fatalf("audit rows = %d, want %d: %#v", len(auditRows), len(wantAudit), auditRows)
	}
	for i, row := range auditRows {
		if row["action"] != wantAudit[i] || row["chain_id"] != "project:"+f.projectID {
			t.Fatalf("audit[%d] = %#v, want action %s", i, row, wantAudit[i])
		}
		var meta map[string]any
		if err := json.Unmarshal([]byte(stringValue(row["metadata_json"])), &meta); err != nil {
			t.Fatalf("audit[%d] metadata_json invalid: %v", i, err)
		}
		if len(meta) == 0 {
			t.Fatalf("audit[%d] empty metadata", i)
		}
	}
	if auditRows[0]["resource_type"] != "conflict" || auditRows[0]["resource_id"] != conflict.ID {
		t.Fatalf("conflict.open audit = %#v", auditRows[0])
	}
	if auditRows[1]["resource_type"] != "conflict" || auditRows[1]["resource_id"] != conflict.ID {
		t.Fatalf("conflict.resolve audit = %#v", auditRows[1])
	}
	if auditRows[2]["resource_type"] != "confirmation" || auditRows[2]["resource_id"] != blocking.ID || auditRows[2]["outcome"] != "success" {
		t.Fatalf("confirmation.request audit = %#v", auditRows[2])
	}
	if auditRows[3]["resource_type"] != "confirmation" || auditRows[3]["resource_id"] != blocking.ID {
		t.Fatalf("confirmation.decide audit = %#v", auditRows[3])
	}
	if auditRows[5]["resource_type"] != "confirmation" || auditRows[5]["resource_id"] != turbo.ID {
		t.Fatalf("confirmation.review audit = %#v", auditRows[5])
	}

	wantOutbox := []string{"conflict.opened", "conflict.resolved", "confirmation.requested", "confirmation.approved", "confirmation.recorded_for_review", "confirmation.reviewed"}
	outboxRows := requireRows(t, f.s, `SELECT event_type, entity_type, entity_id, payload_json FROM outbox_event ORDER BY sequence ASC;`, nil)
	if len(outboxRows) != len(wantOutbox) {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), len(wantOutbox))
	}
	for i, row := range outboxRows {
		if row["event_type"] != wantOutbox[i] || stringValue(row["entity_id"]) == "" {
			t.Fatalf("outbox[%d] = %#v, want %s", i, row, wantOutbox[i])
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(stringValue(row["payload_json"])), &payload); err != nil || len(payload) == 0 {
			t.Fatalf("outbox[%d] payload invalid: %v (%#v)", i, err, row["payload_json"])
		}
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain project: %v", err)
	}

	// Org-scoped conflict writes to the org chain.
	orgIn := baseConflict(f)
	orgIn.Scope = "org"
	orgIn.WorkspaceID = ""
	orgIn.ProjectID = ""
	orgConflict := f.openConflict(t, orgIn)
	if err := events.VerifyChain(ctx, f.s, "org:"+f.orgID); err != nil {
		t.Fatalf("VerifyChain org: %v", err)
	}
	orgAudit := requireRows(t, f.s, `SELECT chain_id FROM audit_event WHERE resource_id = $id AND action = 'conflict.open';`, map[string]any{"id": orgConflict.ID})
	if len(orgAudit) != 1 || orgAudit[0]["chain_id"] != "org:"+f.orgID {
		t.Fatalf("org conflict audit = %#v", orgAudit)
	}

	// Prepare records for rollback checks.
	openForResolve := f.openConflict(t, baseConflict(f))
	pendingForDecide, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("pending_decide"), baseAction(f))
	if err != nil {
		t.Fatalf("request pending decide: %v", err)
	}
	pendingForReviewIn := baseAction(f)
	pendingForReviewIn.RequesterPrincipalID = f.autoAgent.PrincipalID
	pendingForReviewIn.RequesterKind = "agent"
	pendingForReview, err := f.svc.RequestDestructiveAction(ctx, f.autoAgent, metaFor("pending_review"), pendingForReviewIn)
	if err != nil {
		t.Fatalf("request pending review: %v", err)
	}

	conflictBefore := countRows(t, f.s, "conflict_record", "", nil)
	confirmationBefore := countRows(t, f.s, "confirmation_record", "", nil)
	auditBefore := countRows(t, f.s, "audit_event", "", nil)
	outboxBefore := countRows(t, f.s, "outbox_event", "", nil)

	// Rollback: OpenConflict.
	_, err = f.svc.OpenConflict(ctx, f.human, events.Meta{}, baseConflict(f))
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	// Rollback: ResolveConflict.
	_, err = f.svc.ResolveConflict(ctx, f.reviewer, events.Meta{}, ResolveConflictInput{
		OrgID: f.orgID, ConflictID: openForResolve.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID, ResolutionReason: "rollback me", State: "resolved_by_user",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	// Rollback: RequestDestructiveAction.
	_, err = f.svc.RequestDestructiveAction(ctx, f.human, events.Meta{}, baseAction(f))
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	// Rollback: DecideConfirmation.
	_, err = f.svc.DecideConfirmation(ctx, f.reviewer, events.Meta{}, DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: pendingForDecide.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true, Reason: "rollback",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	// Rollback: ReviewRecordedAction.
	_, err = f.svc.ReviewRecordedAction(ctx, f.reviewer, events.Meta{}, ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: pendingForReview.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "rollback",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)

	if got := countRows(t, f.s, "conflict_record", "", nil); got != conflictBefore {
		t.Fatalf("conflict rows after rollbacks = %d, want %d", got, conflictBefore)
	}
	if got := countRows(t, f.s, "confirmation_record", "", nil); got != confirmationBefore {
		t.Fatalf("confirmation rows after rollbacks = %d, want %d", got, confirmationBefore)
	}
	if got := countRows(t, f.s, "audit_event", "", nil); got != auditBefore {
		t.Fatalf("audit rows after rollbacks = %d, want %d", got, auditBefore)
	}
	if got := countRows(t, f.s, "outbox_event", "", nil); got != outboxBefore {
		t.Fatalf("outbox rows after rollbacks = %d, want %d", got, outboxBefore)
	}

	resetConflictRows := requireRows(t, f.s,
		`SELECT state, resolution_actor_principal_id, resolution_reason, resolved_at FROM conflict_record WHERE record::id(id) = $id;`,
		map[string]any{"id": openForResolve.ID})
	if len(resetConflictRows) != 1 || resetConflictRows[0]["state"] != "open" || resetConflictRows[0]["resolution_actor_principal_id"] != nil ||
		resetConflictRows[0]["resolution_reason"] != nil || resetConflictRows[0]["resolved_at"] != nil {
		t.Fatalf("conflict mutated by rolled-back resolve: %#v", resetConflictRows)
	}
	resetDecisionRows := requireRows(t, f.s,
		`SELECT state, approver_principal_id, decided_at FROM confirmation_record WHERE record::id(id) = $id;`,
		map[string]any{"id": pendingForDecide.ID})
	if len(resetDecisionRows) != 1 || resetDecisionRows[0]["state"] != "awaiting_confirmation" || resetDecisionRows[0]["approver_principal_id"] != nil || resetDecisionRows[0]["decided_at"] != nil {
		t.Fatalf("confirmation mutated by rolled-back decision: %#v", resetDecisionRows)
	}
	resetReviewRows := requireRows(t, f.s,
		`SELECT state, review_state, review_actor_principal_id, review_notes FROM confirmation_record WHERE record::id(id) = $id;`,
		map[string]any{"id": pendingForReview.ID})
	if len(resetReviewRows) != 1 || resetReviewRows[0]["state"] != "recorded_for_review" || resetReviewRows[0]["review_state"] != "pending_review" ||
		resetReviewRows[0]["review_actor_principal_id"] != nil || resetReviewRows[0]["review_notes"] != nil {
		t.Fatalf("confirmation mutated by rolled-back review: %#v", resetReviewRows)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain after rollbacks: %v", err)
	}
	if err := events.VerifyChain(ctx, f.s, "org:"+f.orgID); err != nil {
		t.Fatalf("VerifyChain org after rollbacks: %v", err)
	}
}

func TestGovernanceConcurrency(t *testing.T) {
	f := newFixturePool(t, 16)
	ctx := testContext(t)

	// Concurrent conflict resolutions: exactly one winner.
	conflict := f.openConflict(t, baseConflict(f))
	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	conflictErrs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := f.svc.ResolveConflict(ctx, f.reviewer, metaFor(fmt.Sprintf("race_resolve_%d", idx)), ResolveConflictInput{
				OrgID: f.orgID, ConflictID: conflict.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID,
				ResolutionReason: fmt.Sprintf("winner %d", idx), State: "resolved_by_user",
			})
			conflictErrs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	conflictWins := 0
	for _, err := range conflictErrs {
		if err == nil {
			conflictWins++
			continue
		}
		requireAppCode(t, err, apperr.CodeConflict)
	}
	if conflictWins != 1 {
		t.Fatalf("concurrent conflict resolutions succeeded = %d, want 1", conflictWins)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'conflict.resolve' AND resource_id = $id", map[string]any{"id": conflict.ID}); n != 1 {
		t.Fatalf("conflict.resolve audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'conflict.resolved' AND entity_id = $id", map[string]any{"id": conflict.ID}); n != 1 {
		t.Fatalf("conflict.resolved outbox rows = %d, want 1", n)
	}

	// Concurrent decisions: exactly one winner.
	pending, err := f.svc.RequestDestructiveAction(ctx, f.human, metaFor("race_decide_req"), baseAction(f))
	if err != nil {
		t.Fatalf("request for race decide: %v", err)
	}
	start = make(chan struct{})
	decideErrs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor(fmt.Sprintf("race_decide_%d", idx)), DecideConfirmationInput{
				OrgID: f.orgID, ConfirmationID: pending.ID, ApproverPrincipalID: f.reviewer.PrincipalID,
				Approve: idx%2 == 0, Reason: fmt.Sprintf("decision %d", idx),
			})
			decideErrs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	decideWins := 0
	for _, err := range decideErrs {
		if err == nil {
			decideWins++
			continue
		}
		requireAppCode(t, err, apperr.CodeConflict)
	}
	if decideWins != 1 {
		t.Fatalf("concurrent decisions succeeded = %d, want 1", decideWins)
	}
	decideRows := requireRows(t, f.s, `SELECT state, approver_principal_id, decided_at FROM confirmation_record WHERE record::id(id) = $id;`, map[string]any{"id": pending.ID})
	if len(decideRows) != 1 || (decideRows[0]["state"] != "approved" && decideRows[0]["state"] != "denied") ||
		decideRows[0]["approver_principal_id"] != f.reviewer.PrincipalID || decideRows[0]["decided_at"] == nil {
		t.Fatalf("confirmation after concurrent decisions = %#v", decideRows)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'confirmation.decide' AND resource_id = $id", map[string]any{"id": pending.ID}); n != 1 {
		t.Fatalf("confirmation.decide audit rows = %d, want 1", n)
	}

	// Concurrent reviews: exactly one winner.
	recordedIn := baseAction(f)
	recordedIn.RequesterPrincipalID = f.agent.PrincipalID
	recordedIn.RequesterKind = "agent"
	recorded, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("race_review_req"), recordedIn)
	if err != nil {
		t.Fatalf("request for race review: %v", err)
	}
	start = make(chan struct{})
	reviewErrs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor(fmt.Sprintf("race_review_%d", idx)), ReviewConfirmationInput{
				OrgID: f.orgID, ConfirmationID: recorded.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: fmt.Sprintf("review %d", idx),
			})
			reviewErrs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	reviewWins := 0
	for _, err := range reviewErrs {
		if err == nil {
			reviewWins++
			continue
		}
		requireAppCode(t, err, apperr.CodeConflict)
	}
	if reviewWins != 1 {
		t.Fatalf("concurrent reviews succeeded = %d, want 1", reviewWins)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'confirmation.review' AND resource_id = $id", map[string]any{"id": recorded.ID}); n != 1 {
		t.Fatalf("confirmation.review audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'confirmation.reviewed' AND entity_id = $id", map[string]any{"id": recorded.ID}); n != 1 {
		t.Fatalf("confirmation.reviewed outbox rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
