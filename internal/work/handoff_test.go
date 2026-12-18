package work

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestHandoffValidationIncompleteAndComplete(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "handoff task", 3)
	claimed, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_handoff"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	leaseID := *claimed.LeaseID

	otherTask := f.createTask(t, "no lease task", 0)
	baseInput := func() HandoffInput {
		return HandoffInput{
			OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
			TaskID: task.ID, LeaseID: leaseID,
			Outcome: "PASS", Summary: "implemented feature", Evidence: []string{"git:abc123", "test:ok"},
			Complete: false,
		}
	}

	invalidCases := []struct {
		name string
		mod  func(*HandoffInput)
		meta events.Meta
		code apperr.Code
	}{
		{name: "wrong lease", mod: func(in *HandoffInput) { in.LeaseID = mustID(t, prefixLease) }, code: apperr.CodeConflict},
		{name: "blank lease", mod: func(in *HandoffInput) { in.LeaseID = "  " }, code: apperr.CodeInvalidArgument},
		{name: "wrong actor", mod: func(in *HandoffInput) {}, meta: events.Meta{RequestID: "x"}, code: apperr.CodeConflict},
		{name: "blank outcome", mod: func(in *HandoffInput) { in.Outcome = "  " }, code: apperr.CodeInvalidArgument},
		{name: "long outcome", mod: func(in *HandoffInput) { in.Outcome = strings.Repeat("O", maxOutcomeLength+1) }, code: apperr.CodeInvalidArgument},
		{name: "blank summary", mod: func(in *HandoffInput) { in.Summary = "\t" }, code: apperr.CodeInvalidArgument},
		{name: "control summary", mod: func(in *HandoffInput) { in.Summary = "bad\x00summary" }, code: apperr.CodeInvalidArgument},
		{name: "empty evidence", mod: func(in *HandoffInput) { in.Evidence = nil }, code: apperr.CodeInvalidArgument},
		{name: "blank evidence item", mod: func(in *HandoffInput) { in.Evidence = []string{"ok", "  "} }, code: apperr.CodeInvalidArgument},
		{name: "complete without to_status", mod: func(in *HandoffInput) { in.Complete = true; in.ToStatus = " " }, code: apperr.CodeInvalidArgument},
		{name: "incomplete with to_status", mod: func(in *HandoffInput) { in.ToStatus = "doing" }, code: apperr.CodeInvalidArgument},
		{name: "invalid transition", mod: func(in *HandoffInput) { in.Complete = true; in.ToStatus = "done" }, code: apperr.CodeConflict},
		{name: "workspace mismatch", mod: func(in *HandoffInput) { in.WorkspaceID = f.otherWSID }, code: apperr.CodeNotFound},
		{name: "unknown task", mod: func(in *HandoffInput) { in.TaskID = mustID(t, id.PrefixTask) }, code: apperr.CodeNotFound},
		{name: "task without lease", mod: func(in *HandoffInput) { in.TaskID = otherTask.ID; in.LeaseID = mustID(t, prefixLease) }, code: apperr.CodeConflict},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			in := baseInput()
			tc.mod(&in)
			actor := f.agent
			if tc.name == "wrong actor" {
				actor = f.human
				in.LeaseID = leaseID
			}
			meta := metaFor("bad_handoff")
			if tc.meta.RequestID != "" {
				meta = tc.meta
			}
			_, err := f.svc.RecordHandoff(ctx, actor, meta, in)
			requireAppCode(t, err, tc.code)
		})
	}
	_, err = f.svc.RecordHandoff(ctx, f.otherActor, metaFor("cross_org"), baseInput())
	requireAppCode(t, err, apperr.CodeForbidden)

	if n := countRows(t, f.s, "handoff", "", nil); n != 0 {
		t.Fatalf("handoff rows after invalid attempts = %d, want 0", n)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("transition rows after invalid attempts = %d, want 0", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'handoff.record'", nil); n != 0 {
		t.Fatalf("audit handoff.record after invalid attempts = %d, want 0", n)
	}
	stillLeased, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil || stillLeased.LeaseID == nil || *stillLeased.LeaseID != leaseID || stillLeased.Status != "todo" {
		t.Fatalf("task mutated by invalid handoffs: %+v err=%v", stillLeased, err)
	}

	// Incomplete handoff keeps the lease and does not transition.
	incomplete, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_partial"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: "", ProjectID: f.projectID,
		TaskID: task.ID, LeaseID: leaseID,
		Outcome: "PASS", Summary: "  implemented feature  ", Evidence: []string{" git:abc123 ", "test:ok"},
		Complete: false,
	})
	if err != nil {
		t.Fatalf("RecordHandoff incomplete: %v", err)
	}
	if !id.Valid(id.PrefixHandoff, incomplete.ID) {
		t.Fatalf("handoff ID = %q, want valid hof id", incomplete.ID)
	}
	if incomplete.OrgID != f.orgID || incomplete.WorkspaceID != f.wsID || incomplete.ProjectID != f.projectID ||
		incomplete.TaskID != task.ID || incomplete.LeaseID != leaseID || incomplete.AuthorPrincipalID != f.agent.PrincipalID {
		t.Fatalf("incomplete handoff scope mismatch: %+v", incomplete)
	}
	if incomplete.Outcome != "PASS" || incomplete.Summary != "implemented feature" || len(incomplete.Evidence) != 2 ||
		incomplete.Evidence[0] != "git:abc123" || incomplete.Evidence[1] != "test:ok" {
		t.Fatalf("incomplete handoff content mismatch: %+v", incomplete)
	}
	requireTimestamp(t, incomplete.CreatedAt, "handoff created_at")
	afterPartial, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after partial: %v", err)
	}
	if afterPartial.Status != "todo" || afterPartial.LeaseID == nil || *afterPartial.LeaseID != leaseID ||
		afterPartial.LeaseOwner == nil || *afterPartial.LeaseOwner != f.agent.PrincipalID || afterPartial.Attempts != 1 {
		t.Fatalf("incomplete handoff mutated task/lease: %+v", afterPartial)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("task_transition rows after incomplete handoff = %d, want 0", n)
	}
	stored := requireRows(t, f.s, `SELECT evidence_json FROM handoff WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": incomplete.ID})
	var storedEvidence []string
	if len(stored) != 1 || json.Unmarshal([]byte(stringValue(stored[0]["evidence_json"])), &storedEvidence) != nil ||
		len(storedEvidence) != 2 || storedEvidence[0] != "git:abc123" {
		t.Fatalf("stored handoff evidence mismatch: %#v", stored)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'handoff.record'", nil); n != 1 {
		t.Fatalf("audit handoff.record = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'handoff.record'", nil); n != 1 {
		t.Fatalf("outbox handoff.record = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.transition'", nil); n != 0 {
		t.Fatalf("audit task.transition after incomplete handoff = %d, want 0", n)
	}

	// Complete handoff atomically transitions and clears the lease.
	complete, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_complete"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TaskID: task.ID, LeaseID: leaseID,
		Outcome: "DONE", Summary: "ready for review", Evidence: []string{"tests:pass"},
		Complete: true, ToStatus: "doing",
	})
	if err != nil {
		t.Fatalf("RecordHandoff complete: %v", err)
	}
	if complete.ID == incomplete.ID || complete.Outcome != "DONE" || len(complete.Evidence) != 1 || complete.Evidence[0] != "tests:pass" {
		t.Fatalf("complete handoff mismatch: %+v", complete)
	}
	afterComplete, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after complete: %v", err)
	}
	if afterComplete.Status != "doing" || afterComplete.LeaseID != nil || afterComplete.LeaseOwner != nil || afterComplete.LeaseExpiresAt != nil {
		t.Fatalf("complete handoff did not transition/clear lease: %+v", afterComplete)
	}
	transRows := requireRows(t, f.s, `SELECT from_status, to_status, actor_principal_id, lease_id, rationale FROM task_transition WHERE task_id = $id;`, map[string]any{"id": task.ID})
	if len(transRows) != 1 || transRows[0]["from_status"] != "todo" || transRows[0]["to_status"] != "doing" ||
		transRows[0]["actor_principal_id"] != f.agent.PrincipalID || transRows[0]["lease_id"] != leaseID || transRows[0]["rationale"] != nil {
		t.Fatalf("complete handoff transition row mismatch: %#v", transRows)
	}
	if n := countRows(t, f.s, "handoff", "", nil); n != 2 {
		t.Fatalf("handoff rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'handoff.record'", nil); n != 2 {
		t.Fatalf("audit handoff.record = %d, want 2", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.transition'", nil); n != 1 {
		t.Fatalf("audit task.transition = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'handoff.record'", nil); n != 2 {
		t.Fatalf("outbox handoff.record = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.transition'", nil); n != 1 {
		t.Fatalf("outbox task.transition = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}

	// Old lease cannot act after completion.
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("post_renew"), f.orgID, f.projectID, task.ID, leaseID, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("post_transition"), f.orgID, f.projectID, task.ID, "done", leaseID, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("post_handoff"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: leaseID,
		Outcome: "PASS", Summary: "stale", Evidence: []string{"x"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
}

func TestHandoffCompleteWIPAndRollback(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	def := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "doing", WIPLimit: intPtr(1)},
			{Name: "done"},
		},
		Transitions: []TransitionDef{{From: "todo", To: "doing"}, {From: "doing", To: "done"}},
	}
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_handoff_wip"), f.orgID, f.wsID, f.projectID, "WIP", def); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	taskA := f.createTask(t, "A", 0)
	taskB := f.createTask(t, "B", 0)

	claimA, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_a"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskA.ID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("claim A: %v", err)
	}
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_a"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskA.ID, LeaseID: *claimA.LeaseID,
		Outcome: "DONE", Summary: "A done", Evidence: []string{"a:ok"}, Complete: true, ToStatus: "doing",
	}); err != nil {
		t.Fatalf("complete handoff A: %v", err)
	}

	claimB, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_b"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskB.ID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("claim B: %v", err)
	}
	leaseB := *claimB.LeaseID
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_b_wip"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskB.ID, LeaseID: leaseB,
		Outcome: "DONE", Summary: "B blocked by WIP", Evidence: []string{"b:ok"}, Complete: true, ToStatus: "doing",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	// WIP rejection rolls back handoff, transition and lease changes.
	checkB, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, taskB.ID)
	if err != nil {
		t.Fatalf("GetTask B after WIP conflict: %v", err)
	}
	if checkB.Status != "todo" || checkB.LeaseID == nil || *checkB.LeaseID != leaseB || checkB.LeaseOwner == nil || *checkB.LeaseOwner != f.agent.PrincipalID {
		t.Fatalf("B mutated by WIP-rejected handoff: %+v", checkB)
	}
	if n := countRows(t, f.s, "handoff", "", nil); n != 1 {
		t.Fatalf("handoff rows after WIP rejection = %d, want 1", n)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 1 {
		t.Fatalf("transition rows after WIP rejection = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'handoff.record'", nil); n != 1 {
		t.Fatalf("audit handoff.record after WIP rejection = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'handoff.record'", nil); n != 1 {
		t.Fatalf("outbox handoff.record after WIP rejection = %d, want 1", n)
	}

	// Free the WIP slot, then force an audit failure (empty request_id) and
	// verify the whole handoff transaction rolls back.
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("move_a_done"), f.orgID, f.projectID, taskA.ID, "done", "", ""); err != nil {
		t.Fatalf("move A to done: %v", err)
	}
	_, err = f.svc.RecordHandoff(ctx, f.agent, events.Meta{}, HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskB.ID, LeaseID: leaseB,
		Outcome: "DONE", Summary: "B should rollback", Evidence: []string{"b:ok"}, Complete: true, ToStatus: "doing",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	checkB, err = f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, taskB.ID)
	if err != nil {
		t.Fatalf("GetTask B after audit rollback: %v", err)
	}
	if checkB.Status != "todo" || checkB.LeaseID == nil || *checkB.LeaseID != leaseB || checkB.LeaseOwner == nil || *checkB.LeaseOwner != f.agent.PrincipalID {
		t.Fatalf("B mutated by failed audit transaction: %+v", checkB)
	}
	if n := countRows(t, f.s, "handoff", "", nil); n != 1 {
		t.Fatalf("handoff rows after audit rollback = %d, want 1", n)
	}
	// A has two transitions (todo->doing via handoff, doing->done manual).
	if n := countRows(t, f.s, "task_transition", "", nil); n != 2 {
		t.Fatalf("transition rows after audit rollback = %d, want 2", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'handoff.record'", nil); n != 1 {
		t.Fatalf("audit handoff.record after audit rollback = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.transition'", nil); n != 2 {
		t.Fatalf("audit task.transition after audit rollback = %d, want 2", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain after rollback: %v", err)
	}

	// Retry with valid meta succeeds cleanly.
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_b_ok"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskB.ID, LeaseID: leaseB,
		Outcome: "DONE", Summary: "B completes", Evidence: []string{"b:ok"}, Complete: true, ToStatus: "doing",
	}); err != nil {
		t.Fatalf("complete handoff B: %v", err)
	}
	finalB, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, taskB.ID)
	if err != nil {
		t.Fatalf("GetTask B final: %v", err)
	}
	if finalB.Status != "doing" || finalB.LeaseID != nil {
		t.Fatalf("B final mismatch: %+v", finalB)
	}
	if n := countRows(t, f.s, "handoff", "", nil); n != 2 {
		t.Fatalf("final handoff rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 3 {
		t.Fatalf("final transition rows = %d, want 3", n)
	}

	// Incomplete handoff rollback on audit failure leaves lease untouched.
	taskC := f.createTask(t, "C", 0)
	claimC, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_c"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskC.ID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("claim C: %v", err)
	}
	leaseC := *claimC.LeaseID
	_, err = f.svc.RecordHandoff(ctx, f.agent, events.Meta{}, HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: taskC.ID, LeaseID: leaseC,
		Outcome: "PASS", Summary: "C partial", Evidence: []string{"c:log"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	checkC, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, taskC.ID)
	if err != nil || checkC.Status != "todo" || checkC.LeaseID == nil || *checkC.LeaseID != leaseC {
		t.Fatalf("C mutated by failed incomplete handoff audit: %+v err=%v", checkC, err)
	}
	if n := countRows(t, f.s, "handoff", "task_id = $id", map[string]any{"id": taskC.ID}); n != 0 {
		t.Fatalf("C handoff rows after rollback = %d, want 0", n)
	}
}
