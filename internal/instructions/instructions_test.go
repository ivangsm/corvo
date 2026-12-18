package instructions

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func (f *fixture) create(t *testing.T, in CreateInstructionInput) Instruction {
	t.Helper()
	if in.OrgID == "" {
		in.OrgID = f.orgID
	}
	instr, err := f.svc.CreateInstruction(testContext(t), f.human, metaFor("create_"+in.Title), in)
	if err != nil {
		t.Fatalf("CreateInstruction(%q): %v", in.Title, err)
	}
	return instr
}

func TestInstructionScopesPrecedenceAndEffectiveList(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	orgNormal := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "org-normal", Body: "org body", Priority: PriorityNormal})
	orgCritical := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "org-critical", Body: "org critical body", Priority: PriorityCritical})
	wsHigh := f.create(t, CreateInstructionInput{Scope: ScopeWorkspace, WorkspaceID: f.wsID, Title: "ws-high", Body: "ws body", Priority: PriorityHigh})
	projectCritical := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "project-critical", Body: "p critical", Priority: PriorityCritical})
	projectHigh := f.create(t, CreateInstructionInput{Scope: ScopeProject, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "project-high", Body: "p high", Priority: PriorityHigh})
	projectNormal := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "project-normal", Body: "p normal", Priority: PriorityNormal})
	projectLow := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "project-low", Body: "p low", Priority: PriorityLow})
	// Other project/workspace/org scopes that must never leak into project 1.
	f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.project2ID, Title: "other-project-critical", Body: "b", Priority: PriorityCritical})
	f.create(t, CreateInstructionInput{Scope: ScopeWorkspace, WorkspaceID: f.ws2ID, Title: "other-ws-critical", Body: "b", Priority: PriorityCritical})
	if _, err := f.svc.CreateInstruction(ctx, f.otherActor, metaFor("other_org_ins"), CreateInstructionInput{
		OrgID: f.otherOrgID, Scope: ScopeOrg, Title: "other-org-critical", Body: "b", Priority: PriorityCritical,
	}); err != nil {
		t.Fatalf("create other org instruction: %v", err)
	}

	// Default priority is normal and project scope resolves the project workspace.
	defaultPriority := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "project-default", Body: "multi\nline\tbody"})
	if defaultPriority.Priority != PriorityNormal || defaultPriority.Version != 1 || defaultPriority.Status != "active" {
		t.Fatalf("default priority/version/status = %+v", defaultPriority)
	}
	if defaultPriority.WorkspaceID == nil || *defaultPriority.WorkspaceID != f.wsID {
		t.Fatalf("project workspace not resolved: %+v", defaultPriority.WorkspaceID)
	}
	if defaultPriority.ProjectID == nil || *defaultPriority.ProjectID != f.projectID {
		t.Fatalf("project id = %+v", defaultPriority.ProjectID)
	}
	if defaultPriority.CreatedBy != f.human.PrincipalID {
		t.Fatalf("created_by = %q", defaultPriority.CreatedBy)
	}

	// Bump orgNormal to version 3 so newer version wins within equal priority+scope.
	updated, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("bump_org_normal_1"), f.orgID, orgNormal.ID, 1, "org-normal-v2", "org body", "normal", "", nil)
	if err != nil {
		t.Fatalf("bump orgNormal v2: %v", err)
	}
	if updated.Version != 2 {
		t.Fatalf("version after first bump = %d", updated.Version)
	}
	if _, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("bump_org_normal_2"), f.orgID, orgNormal.ID, 2, "org-normal-v3", "org body", "normal", "", nil); err != nil {
		t.Fatalf("bump orgNormal v3: %v", err)
	}

	effective, err := f.svc.ListEffective(ctx, f.human, f.orgID, f.wsID, f.projectID)
	if err != nil {
		t.Fatalf("ListEffective(project): %v", err)
	}
	wantTitles := []string{
		"project-critical",
		"org-critical",
		"project-high",
		"ws-high",
		"project-normal",
		"project-default",
		"org-normal-v3",
		"project-low",
	}
	if defaultPriority.ID < projectNormal.ID {
		wantTitles[4], wantTitles[5] = "project-default", "project-normal"
	}
	if len(effective) != len(wantTitles) {
		t.Fatalf("effective len = %d, want %d: %+v", len(effective), len(wantTitles), effective)
	}
	for i, item := range effective {
		if item.Instruction.Title != wantTitles[i] {
			t.Fatalf("effective[%d].Title = %q, want %q (order: %v)", i, item.Instruction.Title, wantTitles[i], effectiveTitles(effective))
		}
		if item.PrecedenceRank != i+1 {
			t.Fatalf("effective[%d].PrecedenceRank = %d, want %d", i, item.PrecedenceRank, i+1)
		}
		wantReason := fmt.Sprintf("priority=%s; scope=%s", item.Instruction.Priority, item.Instruction.Scope)
		if item.Reason != wantReason {
			t.Fatalf("effective[%d].Reason = %q, want %q", i, item.Reason, wantReason)
		}
	}
	wsEffective, err := f.svc.ListEffective(ctx, f.human, f.orgID, f.wsID, "")
	if err != nil {
		t.Fatalf("ListEffective(workspace): %v", err)
	}
	if got, want := effectiveTitles(wsEffective), []string{"org-critical", "ws-high", "org-normal-v3"}; !equalStrings(got, want) {
		t.Fatalf("workspace effective = %v, want %v", got, want)
	}
	orgEffective, err := f.svc.ListEffective(ctx, f.human, f.orgID, "", "")
	if err != nil {
		t.Fatalf("ListEffective(org): %v", err)
	}
	if got, want := effectiveTitles(orgEffective), []string{"org-critical", "org-normal-v3"}; !equalStrings(got, want) {
		t.Fatalf("org effective = %v, want %v", got, want)
	}
	// Read access requires only actor.OrgID.
	readOnlyActor := events.Actor{OrgID: f.orgID}
	if _, err := f.svc.ListEffective(ctx, readOnlyActor, f.orgID, f.wsID, f.projectID); err != nil {
		t.Fatalf("ListEffective read-only actor: %v", err)
	}

	emptyOrgID := mustID(t, id.PrefixOrganization)
	requireExec(t, f.s, `CREATE organization SET id = $id, name = 'Empty';`, map[string]any{"id": emptyOrgID})
	emptyActor := events.Actor{OrgID: emptyOrgID}
	empty, err := f.svc.ListEffective(ctx, emptyActor, emptyOrgID, "", "")
	if err != nil {
		t.Fatalf("ListEffective(empty org): %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty org effective = %#v, want non-nil empty", empty)
	}

	// Expired and archived instructions are excluded; scope/tenant mismatches fail.
	past := time.Now().UTC().Add(-time.Minute)
	expired := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "expired", Body: "b", Priority: PriorityCritical, ExpiresAt: &past})
	future := time.Now().UTC().Add(time.Hour)
	f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "future", Body: "b", Priority: PriorityLow, ExpiresAt: &future})
	list, err := f.svc.ListEffective(ctx, f.human, f.orgID, "", f.projectID)
	if err != nil {
		t.Fatalf("ListEffective project only: %v", err)
	}
	assertNoTitle(t, effectiveTitles(list), "expired")
	assertHasTitle(t, effectiveTitles(list), "future")
	_ = expired

	if _, err := f.svc.ListEffective(ctx, f.human, f.orgID, "", f.otherProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project effective error = %v, want not_found", err)
	}
	if _, err := f.svc.ListEffective(ctx, f.human, f.orgID, f.otherWSID, ""); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org workspace effective error = %v, want not_found", err)
	}
	if _, err := f.svc.ListEffective(ctx, f.human, f.orgID, f.ws2ID, f.projectID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("inconsistent workspace/project effective error = %v, want not_found", err)
	}
	if _, err := f.svc.ListEffective(ctx, f.otherActor, f.orgID, "", ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org read error = %v, want forbidden", err)
	}

	// Precedence between same priority+scope uses newer version first.
	v1 := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "tie-v1", Body: "b", Priority: PriorityLow})
	v2 := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "tie-v2", Body: "b", Priority: PriorityLow})
	if _, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("tie_v2_update"), f.orgID, v2.ID, 1, "tie-v2", "b", "low", "", nil); err != nil {
		t.Fatalf("update tie v2: %v", err)
	}
	lowList, err := f.svc.ListEffective(ctx, f.human, f.orgID, "", "")
	if err != nil {
		t.Fatalf("ListEffective low: %v", err)
	}
	posV2, posV1 := titleIndex(effectiveTitles(lowList), "tie-v2"), titleIndex(effectiveTitles(lowList), "tie-v1")
	if posV2 < 0 || posV1 < 0 || posV2 > posV1 {
		t.Fatalf("newer version ordering wrong: v2=%d v1=%d titles=%v", posV2, posV1, effectiveTitles(lowList))
	}
	_ = v1
	_ = orgNormal
	_ = orgCritical
	_ = wsHigh
	_ = projectCritical
	_ = projectHigh
	_ = projectNormal
	_ = projectLow
}

func TestInstructionValidation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	base := func() CreateInstructionInput {
		return CreateInstructionInput{OrgID: f.orgID, Scope: ScopeProject, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "T", Body: "B", Priority: PriorityNormal}
	}
	cases := []struct {
		name string
		mod  func(*CreateInstructionInput)
		code apperr.Code
	}{
		{"org scope with workspace", func(in *CreateInstructionInput) { in.Scope = ScopeOrg }, apperr.CodeInvalidArgument},
		{"org scope with project", func(in *CreateInstructionInput) { in.Scope = ScopeOrg; in.WorkspaceID = "" }, apperr.CodeInvalidArgument},
		{"workspace missing workspace", func(in *CreateInstructionInput) { in.Scope = ScopeWorkspace; in.WorkspaceID = "" }, apperr.CodeInvalidArgument},
		{"workspace with project", func(in *CreateInstructionInput) { in.Scope = ScopeWorkspace; in.ProjectID = f.projectID }, apperr.CodeInvalidArgument},
		{"project missing project", func(in *CreateInstructionInput) { in.ProjectID = "" }, apperr.CodeInvalidArgument},
		{"unknown scope", func(in *CreateInstructionInput) { in.Scope = "global" }, apperr.CodeInvalidArgument},
		{"unknown priority", func(in *CreateInstructionInput) { in.Priority = "urgent" }, apperr.CodeInvalidArgument},
		{"blank title", func(in *CreateInstructionInput) { in.Title = "  " }, apperr.CodeInvalidArgument},
		{"blank body", func(in *CreateInstructionInput) { in.Body = "\n\t" }, apperr.CodeInvalidArgument},
		{"title control", func(in *CreateInstructionInput) { in.Title = "bad\nline" }, apperr.CodeInvalidArgument},
		{"body control", func(in *CreateInstructionInput) { in.Body = "bad\x00body" }, apperr.CodeInvalidArgument},
		{"workspace mismatch", func(in *CreateInstructionInput) { in.WorkspaceID = f.ws2ID }, apperr.CodeNotFound},
		{"workspace cross-org", func(in *CreateInstructionInput) {
			in.Scope = ScopeWorkspace
			in.WorkspaceID = f.otherWSID
			in.ProjectID = ""
		}, apperr.CodeNotFound},
		{"project cross-org", func(in *CreateInstructionInput) { in.ProjectID = f.otherProject }, apperr.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			tc.mod(&in)
			_, err := f.svc.CreateInstruction(ctx, f.human, metaFor("bad_"+tc.name), in)
			requireAppCode(t, err, tc.code)
		})
	}
	t.Run("cross-org actor forbidden", func(t *testing.T) {
		in := base()
		_, err := f.svc.CreateInstruction(ctx, f.otherActor, metaFor("cross_org"), in)
		requireAppCode(t, err, apperr.CodeForbidden)
	})
	t.Run("missing organization", func(t *testing.T) {
		orgID := mustID(t, id.PrefixOrganization)
		actor := f.human
		actor.OrgID = orgID
		in := base()
		in.OrgID = orgID
		in.Scope = ScopeOrg
		in.WorkspaceID = ""
		in.ProjectID = ""
		_, err := f.svc.CreateInstruction(ctx, actor, metaFor("missing_org"), in)
		requireAppCode(t, err, apperr.CodeNotFound)
	})
	t.Run("normalizes case and defaults", func(t *testing.T) {
		in := CreateInstructionInput{OrgID: f.orgID, Scope: "Workspace", WorkspaceID: f.wsID, Title: "  Spaced  ", Body: "line1\nline2", Priority: "HIGH"}
		instr, err := f.svc.CreateInstruction(ctx, f.human, metaFor("normalize"), in)
		if err != nil {
			t.Fatalf("normalize create: %v", err)
		}
		if instr.Scope != ScopeWorkspace || instr.Priority != PriorityHigh || instr.Title != "Spaced" || instr.Body != "line1\nline2" {
			t.Fatalf("normalized instruction = %+v", instr)
		}
		if instr.WorkspaceID == nil || *instr.WorkspaceID != f.wsID || instr.ProjectID != nil {
			t.Fatalf("normalized instruction scope ids = %+v/%+v", instr.WorkspaceID, instr.ProjectID)
		}
	})
	if n := countRows(t, f.s, "instruction", "org_id = $org_id", map[string]any{"org_id": f.orgID}); n != 1 {
		t.Fatalf("instruction rows after invalid creates = %d, want 1", n)
	}
}

func TestInstructionUpdateVersionsArchiveExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	expires1 := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	created := f.create(t, CreateInstructionInput{
		Scope: ScopeProject, ProjectID: f.projectID, Title: "v1 title", Body: "v1 body", Priority: PriorityNormal, ExpiresAt: &expires1,
	})
	if created.Version != 1 || created.ExpiresAt == nil {
		t.Fatalf("created = %+v", created)
	}
	revs := requireRows(t, f.s,
		`SELECT instruction_id, org_id, workspace_id, project_id, title, body, priority, status, created_by, version,
			IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at
		FROM instruction_revision WHERE instruction_id = $id ORDER BY version ASC;`,
		map[string]any{"id": created.ID})
	if len(revs) != 1 || revs[0]["title"] != "v1 title" || revs[0]["body"] != "v1 body" || revs[0]["priority"] != "normal" || revs[0]["status"] != "active" {
		t.Fatalf("initial revision = %#v", revs)
	}
	if v, _ := intValue(revs[0]["version"]); v != 1 {
		t.Fatalf("initial revision version = %v", revs[0]["version"])
	}
	if revs[0]["created_by"] != f.human.PrincipalID {
		t.Fatalf("initial revision created_by = %v", revs[0]["created_by"])
	}

	// Stale expected version returns StaleRevision with current version.
	_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("stale0"), f.orgID, created.ID, 0, "x", "y", "high", "", nil)
	requireAppCode(t, err, apperr.CodeStaleRevision)
	if ae, ok := apperr.As(err); !ok || ae.Details["current_version"] != 1 || ae.Details["expected_version"] != 0 {
		t.Fatalf("stale details = %+v", ae)
	}
	gotRows := requireRows(t, f.s, `SELECT version, title FROM instruction WHERE record::id(id) = $id;`, map[string]any{"id": created.ID})
	if len(gotRows) != 1 || gotRows[0]["title"] != "v1 title" {
		t.Fatalf("instruction mutated by stale update: %#v", gotRows)
	}
	if v, _ := intValue(gotRows[0]["version"]); v != 1 {
		t.Fatalf("version after stale update = %d", v)
	}

	// Update keeps status when empty and keeps expires when nil.
	v2, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("update_v2"), f.orgID, created.ID, 1, "v2 title", "v2 body\nline", "high", "", nil)
	if err != nil {
		t.Fatalf("update v2: %v", err)
	}
	if v2.Version != 2 || v2.Title != "v2 title" || v2.Body != "v2 body\nline" || v2.Priority != PriorityHigh || v2.Status != "active" {
		t.Fatalf("v2 = %+v", v2)
	}
	if v2.ExpiresAt == nil {
		t.Fatalf("v2 lost expires_at")
	}
	exp2, _ := time.Parse(time.RFC3339Nano, *v2.ExpiresAt)
	if !exp2.Equal(expires1) {
		t.Fatalf("v2 expires_at = %v, want kept %v", exp2, expires1)
	}

	// Archive, then restore with new expiry.
	v3, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("archive"), f.orgID, created.ID, 2, "v3 title", "v3 body", "low", "archived", nil)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	if v3.Version != 3 || v3.Status != "archived" || v3.Priority != PriorityLow {
		t.Fatalf("v3 = %+v", v3)
	}
	eff, err := f.svc.ListEffective(ctx, f.human, f.orgID, "", f.projectID)
	if err != nil {
		t.Fatalf("ListEffective archived: %v", err)
	}
	if titleIndex(effectiveTitles(eff), "v3 title") >= 0 {
		t.Fatalf("archived instruction present in effective list: %v", effectiveTitles(eff))
	}

	expires3 := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	v4, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("restore_expired"), f.orgID, created.ID, 3, "v4 title", "v4 body", "normal", "active", &expires3)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if v4.Version != 4 || v4.Status != "active" || v4.ExpiresAt == nil {
		t.Fatalf("v4 = %+v", v4)
	}
	exp4, _ := time.Parse(time.RFC3339Nano, *v4.ExpiresAt)
	if !exp4.Equal(expires3) {
		t.Fatalf("v4 expires_at = %v, want %v", exp4, expires3)
	}

	// Replace expiry with a past timestamp: active but excluded from effective.
	past := time.Now().UTC().Add(-time.Minute)
	v5, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("expire"), f.orgID, created.ID, 4, "v5 title", "v5 body", "normal", "active", &past)
	if err != nil {
		t.Fatalf("expire update: %v", err)
	}
	if v5.Version != 5 || v5.Status != "active" {
		t.Fatalf("v5 = %+v", v5)
	}
	eff, err = f.svc.ListEffective(ctx, f.human, f.orgID, "", f.projectID)
	if err != nil {
		t.Fatalf("ListEffective expired: %v", err)
	}
	if titleIndex(effectiveTitles(eff), "v5 title") >= 0 {
		t.Fatalf("expired instruction present in effective list: %v", effectiveTitles(eff))
	}

	// Invalid updates.
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("bad_status"), f.orgID, created.ID, 5, "t", "b", "normal", "deleted", nil)
		return err
	}(), apperr.CodeInvalidArgument)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("bad_priority"), f.orgID, created.ID, 5, "t", "b", "urgent", "active", nil)
		return err
	}(), apperr.CodeInvalidArgument)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("blank_title"), f.orgID, created.ID, 5, " ", "b", "normal", "active", nil)
		return err
	}(), apperr.CodeInvalidArgument)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("missing"), f.orgID, mustID(t, id.PrefixInstruction), 1, "t", "b", "normal", "active", nil)
		return err
	}(), apperr.CodeNotFound)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("post_stale"), f.orgID, created.ID, 4, "t", "b", "normal", "active", nil)
		return err
	}(), apperr.CodeStaleRevision)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.otherActor, metaFor("cross_actor"), f.orgID, created.ID, 5, "t", "b", "normal", "active", nil)
		return err
	}(), apperr.CodeForbidden)
	requireAppCode(t, func() error {
		_, err := f.svc.UpdateInstruction(ctx, f.otherActor, metaFor("cross_org_missing"), f.otherOrgID, created.ID, 5, "t", "b", "normal", "active", nil)
		return err
	}(), apperr.CodeNotFound)

	// Five immutable snapshots, one per version, with the expected titles.
	revs = requireRows(t, f.s,
		`SELECT version, title, body, priority, status FROM instruction_revision WHERE instruction_id = $id ORDER BY version ASC;`,
		map[string]any{"id": created.ID})
	if len(revs) != 5 {
		t.Fatalf("revision count = %d, want 5", len(revs))
	}
	wantTitles := []string{"v1 title", "v2 title", "v3 title", "v4 title", "v5 title"}
	wantStatus := []string{"active", "active", "archived", "active", "active"}
	wantPriority := []string{"normal", "high", "low", "normal", "normal"}
	for i, row := range revs {
		v, _ := intValue(row["version"])
		if v != i+1 || row["title"] != wantTitles[i] || row["status"] != wantStatus[i] || row["priority"] != wantPriority[i] {
			t.Fatalf("revision[%d] = %#v", i, row)
		}
	}
	// Revision expiry semantics: v1/v2/v3 retain expires1; v4 has expires3; v5 has past.
	revExpiry := requireRows(t, f.s,
		`SELECT version, IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at
		FROM instruction_revision WHERE instruction_id = $id ORDER BY version ASC;`,
		map[string]any{"id": created.ID})
	for i, row := range revExpiry {
		expStr, _ := row["expires_at"].(string)
		parsed, err := time.Parse(time.RFC3339Nano, expStr)
		if err != nil {
			t.Fatalf("revision[%d] expires_at decode: %v", i, err)
		}
		var want time.Time
		switch i {
		case 0, 1:
			want = expires1
		case 2:
			want = expires1
		case 3:
			want = expires3
		case 4:
			want = past
		}
		if !parsed.Equal(want) {
			t.Fatalf("revision[%d] expires_at = %v, want %v", i, parsed, want)
		}
	}
}

func TestInstructionAcknowledgeIdempotentAndIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	instr := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "ack me", Body: "body", Priority: PriorityHigh})

	first, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack1"), f.orgID, instr.ID)
	if err != nil {
		t.Fatalf("Acknowledge first: %v", err)
	}
	if first.ID == "" || first.OrgID != f.orgID || first.InstructionID != instr.ID || first.PrincipalID != f.human.PrincipalID {
		t.Fatalf("ack first = %+v", first)
	}
	if _, err := time.Parse(time.RFC3339Nano, first.AcknowledgedAt); err != nil {
		t.Fatalf("ack timestamp = %q: %v", first.AcknowledgedAt, err)
	}
	second, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack2"), f.orgID, instr.ID)
	if err != nil {
		t.Fatalf("Acknowledge second: %v", err)
	}
	if second != first {
		t.Fatalf("idempotent ack mismatch: first=%+v second=%+v", first, second)
	}
	if n := countRows(t, f.s, "instruction_ack", "instruction_id = $id", map[string]any{"id": instr.ID}); n != 1 {
		t.Fatalf("ack rows after duplicate = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'instruction.acknowledge'", nil); n != 1 {
		t.Fatalf("ack audit rows after duplicate = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'instruction.acknowledged'", nil); n != 1 {
		t.Fatalf("ack outbox rows after duplicate = %d, want 1", n)
	}

	agentAck, err := f.svc.Acknowledge(ctx, f.agent, metaFor("ack_agent"), f.orgID, instr.ID)
	if err != nil {
		t.Fatalf("Acknowledge agent: %v", err)
	}
	if agentAck.ID == first.ID || agentAck.PrincipalID != f.agent.PrincipalID {
		t.Fatalf("agent ack = %+v", agentAck)
	}
	if n := countRows(t, f.s, "instruction_ack", "instruction_id = $id", map[string]any{"id": instr.ID}); n != 2 {
		t.Fatalf("ack rows = %d, want 2", n)
	}

	// Concurrent acknowledgements by one principal produce exactly one row and event.
	concurrentIns := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "concurrent ack", Body: "body", Priority: PriorityNormal})
	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]Acknowledgement, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = f.svc.Acknowledge(ctx, f.reviewer, metaFor(fmt.Sprintf("ack_concurrent_%d", idx)), f.orgID, concurrentIns.ID)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent ack[%d]: %v", i, errs[i])
		}
		if results[i].ID == "" || results[i] != results[0] {
			t.Fatalf("concurrent ack[%d] = %+v, want %+v", i, results[i], results[0])
		}
	}
	if n := countRows(t, f.s, "instruction_ack", "instruction_id = $id", map[string]any{"id": concurrentIns.ID}); n != 1 {
		t.Fatalf("concurrent ack rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'instruction.acknowledged' AND entity_id = $id", map[string]any{"id": concurrentIns.ID}); n != 1 {
		t.Fatalf("concurrent ack outbox rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'instruction.acknowledge'", nil); n != 3 {
		t.Fatalf("total ack audit rows = %d, want 3", n)
	}

	// Tenant isolation.
	if _, err := f.svc.Acknowledge(ctx, f.otherActor, metaFor("ack_cross_actor"), f.orgID, instr.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor ack error = %v, want forbidden", err)
	}
	if _, err := f.svc.Acknowledge(ctx, f.otherActor, metaFor("ack_cross_org"), f.otherOrgID, instr.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org instruction ack error = %v, want not_found", err)
	}
	if _, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack_missing"), f.orgID, mustID(t, id.PrefixInstruction)); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing instruction ack error = %v, want not_found", err)
	}
}

func TestInstructionAuditOutboxAndRollback(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	instr := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "audited", Body: "body", Priority: PriorityNormal})
	if _, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("audit_update"), f.orgID, instr.ID, 1, "audited v2", "body", "high", "", nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := f.svc.Acknowledge(ctx, f.agent, metaFor("audit_ack"), f.orgID, instr.ID); err != nil {
		t.Fatalf("ack: %v", err)
	}

	auditRows := requireRows(t, f.s,
		`SELECT action, resource_type, resource_id, chain_id, actor_principal_id, outcome
		FROM audit_event WHERE project_id = $project_id ORDER BY chain_seq ASC;`,
		map[string]any{"project_id": f.projectID})
	if len(auditRows) != 3 {
		t.Fatalf("audit rows = %d, want 3: %#v", len(auditRows), auditRows)
	}
	wantActions := []string{"instruction.create", "instruction.update", "instruction.acknowledge"}
	for i, row := range auditRows {
		if row["action"] != wantActions[i] || row["resource_type"] != "instruction" || row["resource_id"] != instr.ID ||
			row["chain_id"] != "project:"+f.projectID || row["outcome"] != "success" {
			t.Fatalf("audit[%d] = %#v", i, row)
		}
	}
	outboxRows := requireRows(t, f.s, `SELECT event_type, entity_type, entity_id FROM outbox_event ORDER BY sequence ASC;`, nil)
	wantOutbox := []string{"instruction.created", "instruction.updated", "instruction.acknowledged"}
	if len(outboxRows) != len(wantOutbox) {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), len(wantOutbox))
	}
	for i, row := range outboxRows {
		if row["event_type"] != wantOutbox[i] || row["entity_type"] != "instruction" || row["entity_id"] != instr.ID {
			t.Fatalf("outbox[%d] = %#v", i, row)
		}
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain project: %v", err)
	}

	// Rollback on audit failure (empty request_id): create.
	insBefore := countRows(t, f.s, "instruction", "", nil)
	revBefore := countRows(t, f.s, "instruction_revision", "", nil)
	ackBefore := countRows(t, f.s, "instruction_ack", "", nil)
	auditBefore := countRows(t, f.s, "audit_event", "", nil)
	outboxBefore := countRows(t, f.s, "outbox_event", "", nil)

	_, err := f.svc.CreateInstruction(ctx, f.human, events.Meta{}, CreateInstructionInput{
		OrgID: f.orgID, Scope: ScopeProject, ProjectID: f.projectID, Title: "rollback create", Body: "b", Priority: PriorityNormal,
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	if got := countRows(t, f.s, "instruction", "", nil); got != insBefore {
		t.Fatalf("instructions after rolled-back create = %d, want %d", got, insBefore)
	}
	if got := countRows(t, f.s, "instruction_revision", "", nil); got != revBefore {
		t.Fatalf("revisions after rolled-back create = %d, want %d", got, revBefore)
	}
	if got := countRows(t, f.s, "audit_event", "", nil); got != auditBefore {
		t.Fatalf("audit after rolled-back create = %d, want %d", got, auditBefore)
	}
	if got := countRows(t, f.s, "outbox_event", "", nil); got != outboxBefore {
		t.Fatalf("outbox after rolled-back create = %d, want %d", got, outboxBefore)
	}

	// Rollback on audit failure: update.
	_, err = f.svc.UpdateInstruction(ctx, f.human, events.Meta{}, f.orgID, instr.ID, 2, "should not persist", "b", "low", "archived", nil)
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	rows := requireRows(t, f.s, `SELECT title, version, status, priority FROM instruction WHERE record::id(id) = $id;`, map[string]any{"id": instr.ID})
	if len(rows) != 1 || rows[0]["title"] != "audited v2" || rows[0]["status"] != "active" || rows[0]["priority"] != "high" {
		t.Fatalf("instruction mutated by rolled-back update: %#v", rows)
	}
	if v, _ := intValue(rows[0]["version"]); v != 2 {
		t.Fatalf("version after rolled-back update = %d, want 2", v)
	}
	if got := countRows(t, f.s, "instruction_revision", "", nil); got != revBefore {
		t.Fatalf("revisions after rolled-back update = %d, want %d", got, revBefore)
	}
	if got := countRows(t, f.s, "audit_event", "", nil); got != auditBefore {
		t.Fatalf("audit after rolled-back update = %d, want %d", got, auditBefore)
	}

	// Rollback on audit failure: acknowledge by a principal with no ack yet.
	_, err = f.svc.Acknowledge(ctx, f.reviewer, events.Meta{}, f.orgID, instr.ID)
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	if got := countRows(t, f.s, "instruction_ack", "principal_id = $principal_id", map[string]any{"principal_id": f.reviewer.PrincipalID}); got != 0 {
		t.Fatalf("ack rows after rolled-back ack = %d, want 0", got)
	}
	if got := countRows(t, f.s, "instruction_ack", "", nil); got != ackBefore {
		t.Fatalf("ack rows after rolled-back ack = %d, want %d", got, ackBefore)
	}
	if got := countRows(t, f.s, "outbox_event", "", nil); got != outboxBefore {
		t.Fatalf("outbox after rolled-back ack = %d, want %d", got, outboxBefore)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain after rollbacks: %v", err)
	}

	// Org-scoped instruction writes to the org audit chain.
	orgInstr := f.create(t, CreateInstructionInput{Scope: ScopeOrg, Title: "org chain", Body: "b", Priority: PriorityNormal})
	if orgInstr.ID == "" {
		t.Fatalf("org instruction create failed")
	}
	if err := events.VerifyChain(ctx, f.s, "org:"+f.orgID); err != nil {
		t.Fatalf("VerifyChain org: %v", err)
	}
	orgAudit := requireRows(t, f.s, `SELECT chain_id FROM audit_event WHERE resource_id = $id AND action = 'instruction.create';`, map[string]any{"id": orgInstr.ID})
	if len(orgAudit) != 1 || orgAudit[0]["chain_id"] != "org:"+f.orgID {
		t.Fatalf("org instruction audit = %#v", orgAudit)
	}
}

func TestInstructionConcurrentUpdateSingleWinner(t *testing.T) {
	f := newFixturePool(t, 16)
	ctx := testContext(t)
	instr := f.create(t, CreateInstructionInput{Scope: ScopeProject, ProjectID: f.projectID, Title: "race", Body: "body", Priority: PriorityNormal})

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, workers)
	titles := make([]string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			updated, err := f.svc.UpdateInstruction(ctx, f.human, metaFor(fmt.Sprintf("race_update_%d", idx)), f.orgID, instr.ID, 1,
				fmt.Sprintf("winner-%d", idx), "body", "high", "active", nil)
			if err == nil {
				titles[idx] = updated.Title
			}
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	successes := 0
	winner := ""
	for i, err := range errs {
		if err == nil {
			successes++
			winner = titles[i]
			continue
		}
		requireAppCode(t, err, apperr.CodeStaleRevision)
	}
	if successes != 1 {
		t.Fatalf("concurrent update successes = %d, want 1", successes)
	}
	rows := requireRows(t, f.s, `SELECT title, version FROM instruction WHERE record::id(id) = $id;`, map[string]any{"id": instr.ID})
	if len(rows) != 1 || rows[0]["title"] != winner {
		t.Fatalf("final instruction = %#v, want winner %q", rows, winner)
	}
	if v, _ := intValue(rows[0]["version"]); v != 2 {
		t.Fatalf("final version = %d, want 2", v)
	}
	if n := countRows(t, f.s, "instruction_revision", "instruction_id = $id", map[string]any{"id": instr.ID}); n != 2 {
		t.Fatalf("revision rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'instruction.update' AND resource_id = $id", map[string]any{"id": instr.ID}); n != 1 {
		t.Fatalf("update audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'instruction.updated' AND entity_id = $id", map[string]any{"id": instr.ID}); n != 1 {
		t.Fatalf("update outbox rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func effectiveTitles(items []EffectiveInstruction) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.Instruction.Title
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func titleIndex(titles []string, want string) int {
	for i, title := range titles {
		if title == want {
			return i
		}
	}
	return -1
}

func assertNoTitle(t *testing.T, titles []string, want string) {
	t.Helper()
	if titleIndex(titles, want) >= 0 {
		t.Fatalf("unexpected title %q in %v", want, titles)
	}
}

func assertHasTitle(t *testing.T, titles []string, want string) {
	t.Helper()
	if titleIndex(titles, want) < 0 {
		t.Fatalf("missing title %q in %v", want, titles)
	}
}
