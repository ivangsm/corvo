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

func TestCreateTaskAutoSeedsDefaultWorkflow(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	task, err := f.svc.CreateTask(ctx, f.human, metaFor("auto_wf"), CreateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "seed task",
	})
	if err != nil {
		t.Fatalf("CreateTask with no workflow: %v", err)
	}
	if task.Status != "todo" {
		t.Fatalf("task status = %q, want default initial state todo", task.Status)
	}
	wf, err := f.svc.GetWorkflow(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("GetWorkflow after auto-seed: %v", err)
	}
	if wf.Name != DefaultWorkflowName || wf.Version != 1 || wf.ID != task.WorkflowID || task.WorkflowVersion != 1 {
		t.Fatalf("auto-seeded workflow = %+v, task workflow = %s/%d", wf, task.WorkflowID, task.WorkflowVersion)
	}
	if wf.Definition.InitialState != "todo" || len(wf.Definition.States) != 3 || len(wf.Definition.Transitions) != 3 {
		t.Fatalf("default workflow definition = %+v", wf.Definition)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'workflow.upsert'", nil); n != 1 {
		t.Fatalf("workflow.upsert audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.create'", nil); n != 1 {
		t.Fatalf("task.create audit rows = %d, want 1", n)
	}
}

func TestTaskCreateGetListAndValidation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	wf := f.createStandardWorkflow(t)
	due := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	parentTask, err := f.svc.CreateTask(ctx, f.human, metaFor("parent"), CreateTaskInput{
		OrgID:               f.orgID,
		WorkspaceID:         f.wsID,
		ProjectID:           f.projectID,
		Title:               "Parent task",
		Priority:            7,
		AssigneePrincipalID: f.agent.PrincipalID,
		DueAt:               &due,
	})
	if err != nil {
		t.Fatalf("CreateTask parent: %v", err)
	}
	if !id.Valid(id.PrefixTask, parentTask.ID) {
		t.Fatalf("task ID = %q, want valid tsk id", parentTask.ID)
	}
	if parentTask.OrgID != f.orgID || parentTask.WorkspaceID != f.wsID || parentTask.ProjectID != f.projectID ||
		parentTask.WorkflowID != wf.ID || parentTask.WorkflowVersion != 1 {
		t.Fatalf("task scope/workflow mismatch: %+v", parentTask)
	}
	if parentTask.Title != "Parent task" || parentTask.Description != nil || parentTask.Status != "todo" ||
		parentTask.Priority != 7 || parentTask.ParentTaskID != nil {
		t.Fatalf("task fields mismatch: %+v", parentTask)
	}
	if parentTask.AssigneePrincipalID == nil || *parentTask.AssigneePrincipalID != f.agent.PrincipalID {
		t.Fatalf("task assignee mismatch: %+v", parentTask.AssigneePrincipalID)
	}
	if parentTask.DueAt == nil {
		t.Fatalf("task due_at is nil")
	}
	if gotDue := requireTimestamp(t, *parentTask.DueAt, "task due_at"); !gotDue.Equal(due) {
		t.Fatalf("task due_at = %s, want %s", gotDue, due)
	}
	if parentTask.LeaseID != nil || parentTask.LeaseOwner != nil || parentTask.LeaseExpiresAt != nil {
		t.Fatalf("new task unexpectedly leased: %+v", parentTask)
	}
	if parentTask.Attempts != 0 || parentTask.CreatedBy != f.human.PrincipalID {
		t.Fatalf("task attempts/created_by mismatch: %+v", parentTask)
	}
	requireTimestamp(t, parentTask.CreatedAt, "task created_at")
	requireTimestamp(t, parentTask.UpdatedAt, "task updated_at")

	// Blank workspace defaults to the project workspace; parent verifies subtask link.
	child, err := f.svc.CreateTask(ctx, f.agent, metaFor("child"), CreateTaskInput{
		OrgID:        f.orgID,
		ProjectID:    f.projectID,
		Title:        "Child task",
		Description:  "  child details  ",
		ParentTaskID: parentTask.ID,
	})
	if err != nil {
		t.Fatalf("CreateTask child: %v", err)
	}
	if child.WorkspaceID != f.wsID || child.Description == nil || *child.Description != "child details" {
		t.Fatalf("child workspace/description mismatch: %+v", child)
	}
	if child.ParentTaskID == nil || *child.ParentTaskID != parentTask.ID {
		t.Fatalf("child parent_task_id mismatch: %+v", child.ParentTaskID)
	}
	if child.AssigneePrincipalID != nil || child.DueAt != nil || child.Priority != 0 {
		t.Fatalf("child optional fields mismatch: %+v", child)
	}
	if child.CreatedBy != f.agent.PrincipalID {
		t.Fatalf("child created_by = %q, want agent", child.CreatedBy)
	}

	invalidCases := []struct {
		name string
		in   CreateTaskInput
		code apperr.Code
	}{
		{name: "blank title", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "  "}, code: apperr.CodeInvalidArgument},
		{name: "control title", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "bad\x01title"}, code: apperr.CodeInvalidArgument},
		{name: "long title", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: strings.Repeat("a", maxTitleLength+1)}, code: apperr.CodeInvalidArgument},
		{name: "long description", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "ok", Description: strings.Repeat("d", maxDescriptionLength+1)}, code: apperr.CodeInvalidArgument},
		{name: "control description", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "ok", Description: "bad\x01desc"}, code: apperr.CodeInvalidArgument},
		{name: "workspace mismatch", in: CreateTaskInput{OrgID: f.orgID, WorkspaceID: f.otherWSID, ProjectID: f.projectID, Title: "ok"}, code: apperr.CodeNotFound},
		{name: "unknown parent", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "ok", ParentTaskID: mustID(t, id.PrefixTask)}, code: apperr.CodeNotFound},
		{name: "unknown assignee", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "ok", AssigneePrincipalID: mustID(t, id.PrefixPrincipal)}, code: apperr.CodeNotFound},
		{name: "other-org assignee", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, Title: "ok", AssigneePrincipalID: f.otherActor.PrincipalID}, code: apperr.CodeNotFound},
		{name: "unknown project", in: CreateTaskInput{OrgID: f.orgID, ProjectID: mustID(t, id.PrefixProject), Title: "ok"}, code: apperr.CodeNotFound},
		{name: "cross-org project", in: CreateTaskInput{OrgID: f.orgID, ProjectID: f.otherProj, Title: "ok"}, code: apperr.CodeNotFound},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.CreateTask(ctx, f.human, metaFor("bad"), tc.in)
			requireAppCode(t, err, tc.code)
		})
	}
	if n := countRows(t, f.s, "task", "", nil); n != 2 {
		t.Fatalf("task rows after failed creates = %d, want 2", n)
	}

	got, err := f.svc.GetTask(ctx, f.agent, f.orgID, f.projectID, parentTask.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.ID != parentTask.ID || got.Title != "Parent task" || got.Priority != 7 || got.AssigneePrincipalID == nil || *got.AssigneePrincipalID != f.agent.PrincipalID {
		t.Fatalf("GetTask mismatch: %+v", got)
	}
	_, err = f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, mustID(t, id.PrefixTask))
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.GetTask(ctx, f.otherActor, f.orgID, f.projectID, parentTask.ID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, "  ")
	requireAppCode(t, err, apperr.CodeInvalidArgument)

	all, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListTasks all = %d tasks, want 2", len(all))
	}
	byStatus, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{Status: "todo"})
	if err != nil || len(byStatus) != 2 {
		t.Fatalf("ListTasks status todo: len=%d err=%v", len(byStatus), err)
	}
	byAssignee, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{AssigneePrincipalID: f.agent.PrincipalID})
	if err != nil || len(byAssignee) != 1 || byAssignee[0].ID != parentTask.ID {
		t.Fatalf("ListTasks assignee: %+v err=%v", byAssignee, err)
	}
	byParent, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{ParentTaskID: parentTask.ID})
	if err != nil || len(byParent) != 1 || byParent[0].ID != child.ID {
		t.Fatalf("ListTasks parent: %+v err=%v", byParent, err)
	}
	combined, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{Status: "todo", AssigneePrincipalID: f.agent.PrincipalID, ParentTaskID: parentTask.ID})
	if err != nil || len(combined) != 0 || combined == nil {
		t.Fatalf("ListTasks combined no-match: len=%d nil=%v err=%v", len(combined), combined == nil, err)
	}
	_, err = f.svc.ListTasks(ctx, f.human, f.orgID, mustID(t, id.PrefixProject), TaskFilter{})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListTasks(ctx, f.otherActor, f.orgID, f.projectID, TaskFilter{})
	requireAppCode(t, err, apperr.CodeForbidden)

	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("task_transition rows after create = %d, want 0", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.create'", nil); n != 2 {
		t.Fatalf("audit task.create rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.create'", nil); n != 2 {
		t.Fatalf("outbox task.create rows = %d, want 2", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestTaskWorkflowVersionSnapshot(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	wfV1 := f.createStandardWorkflow(t)
	taskOld := f.createTask(t, "old task", 0)
	if taskOld.WorkflowVersion != 1 || taskOld.WorkflowID != wfV1.ID {
		t.Fatalf("old task workflow snapshot mismatch: %+v", taskOld)
	}

	v2 := WorkflowDefinition{
		InitialState: "todo",
		States:       []StateDef{{Name: "todo"}, {Name: "done"}},
		Transitions:  []TransitionDef{{From: "todo", To: "done"}},
	}
	wfV2, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_v2"), f.orgID, f.wsID, f.projectID, "V2", v2)
	if err != nil {
		t.Fatalf("update workflow v2: %v", err)
	}
	if wfV2.Version != 2 {
		t.Fatalf("workflow v2 version = %d, want 2", wfV2.Version)
	}
	oldReloaded, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, taskOld.ID)
	if err != nil {
		t.Fatalf("GetTask old: %v", err)
	}
	if oldReloaded.WorkflowVersion != 1 {
		t.Fatalf("old task workflow_version = %d, want 1", oldReloaded.WorkflowVersion)
	}
	taskNew := f.createTask(t, "new task", 0)
	if taskNew.WorkflowVersion != 2 {
		t.Fatalf("new task workflow_version = %d, want 2", taskNew.WorkflowVersion)
	}

	// Old task still follows v1 transitions and states.
	transOld, err := f.svc.TransitionTask(ctx, f.human, metaFor("old_move"), f.orgID, f.projectID, taskOld.ID, "doing", "", "v1 transition")
	if err != nil {
		t.Fatalf("TransitionTask old v1 todo->doing: %v", err)
	}
	if transOld.Status != "doing" || transOld.WorkflowVersion != 1 {
		t.Fatalf("old task after v1 transition: %+v", transOld)
	}

	// New task follows v2: todo->doing is not allowed, todo->done is.
	_, err = f.svc.TransitionTask(ctx, f.human, metaFor("new_bad"), f.orgID, f.projectID, taskNew.ID, "doing", "", "")
	requireAppCode(t, err, apperr.CodeConflict)
	transNew, err := f.svc.TransitionTask(ctx, f.human, metaFor("new_ok"), f.orgID, f.projectID, taskNew.ID, "done", "", "v2 transition")
	if err != nil {
		t.Fatalf("TransitionTask new v2 todo->done: %v", err)
	}
	if transNew.Status != "done" || transNew.WorkflowVersion != 2 {
		t.Fatalf("new task after v2 transition: %+v", transNew)
	}

	// Both immutable snapshots remain present.
	if n := countRows(t, f.s, "workflow_version", "workflow_id = $id", map[string]any{"id": wfV1.ID}); n != 2 {
		t.Fatalf("workflow_version rows = %d, want 2", n)
	}
	current, err := f.svc.GetWorkflow(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("GetWorkflow current: %v", err)
	}
	if current.Version != 2 || len(current.Definition.States) != 2 {
		t.Fatalf("GetWorkflow current mismatch: %+v", current)
	}
}

func TestClaimRenewAndFencing(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	low := f.createTask(t, "low", 1)
	highOld := f.createTask(t, "high-old", 10)
	highNew := f.createTask(t, "high-new", 10)
	terminal := f.createTask(t, "terminal", 100)
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("term1"), f.orgID, f.projectID, terminal.ID, "doing", "", ""); err != nil {
		t.Fatalf("prepare terminal doing: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("term2"), f.orgID, f.projectID, terminal.ID, "done", "", ""); err != nil {
		t.Fatalf("prepare terminal done: %v", err)
	}

	for _, ttl := range []time.Duration{0, -time.Second, 25 * time.Hour} {
		_, err := f.svc.ClaimTask(ctx, f.agent, metaFor("bad_ttl"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: low.ID, LeaseTTL: ttl})
		requireAppCode(t, err, apperr.CodeInvalidArgument)
	}

	// Empty TaskID claims highest priority then oldest created task, skipping terminal tasks.
	claim1, err := f.svc.ClaimTask(ctx, f.human, metaFor("claim1"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("ClaimTask auto 1: %v", err)
	}
	if claim1.ID != highOld.ID {
		t.Fatalf("auto claim 1 picked %q, want high-old %q", claim1.ID, highOld.ID)
	}
	if claim1.LeaseID == nil || !id.Valid(prefixLease, *claim1.LeaseID) {
		t.Fatalf("claim1 lease ID invalid: %+v", claim1.LeaseID)
	}
	lease1 := *claim1.LeaseID
	if claim1.LeaseOwner == nil || *claim1.LeaseOwner != f.human.PrincipalID {
		t.Fatalf("claim1 lease owner mismatch: %+v", claim1.LeaseOwner)
	}
	if claim1.Attempts != 1 {
		t.Fatalf("claim1 attempts = %d, want 1", claim1.Attempts)
	}
	expires1 := requireOptionalTimestamp(t, claim1.LeaseExpiresAt, "claim1 lease_expires_at")
	if time.Until(expires1) < 30*time.Second || time.Until(expires1) > 2*time.Minute {
		t.Fatalf("claim1 lease expiry %s out of expected range", expires1)
	}

	claim2, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim2"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("ClaimTask auto 2: %v", err)
	}
	if claim2.ID != highNew.ID {
		t.Fatalf("auto claim 2 picked %q, want high-new %q", claim2.ID, highNew.ID)
	}
	lease2 := *claim2.LeaseID

	claim3, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim3"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: low.ID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("ClaimTask explicit low: %v", err)
	}
	if claim3.ID != low.ID || claim3.Attempts != 1 {
		t.Fatalf("claim3 mismatch: %+v", claim3)
	}
	lease3 := *claim3.LeaseID

	_, err = f.svc.ClaimTask(ctx, f.agent, metaFor("auto_none"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeConflict)

	_, err = f.svc.ClaimTask(ctx, f.agent, metaFor("dup"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: highOld.ID, LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.ClaimTask(ctx, f.agent, metaFor("terminal"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: terminal.ID, LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.ClaimTask(ctx, f.human, metaFor("unknown"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: mustID(t, id.PrefixTask), LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ClaimTask(ctx, f.agent, metaFor("ws_bad"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.otherWSID, ProjectID: f.projectID, TaskID: highNew.ID, LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ClaimTask(ctx, f.otherActor, metaFor("cross_org"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: highNew.ID, LeaseTTL: time.Minute})
	requireAppCode(t, err, apperr.CodeForbidden)

	// Renewal succeeds with matching lease and owner and extends expiry.
	beforeRenew := requireOptionalTimestamp(t, claim3.LeaseExpiresAt, "claim3 lease_expires_at")
	time.Sleep(20 * time.Millisecond)
	renewed, err := f.svc.RenewLease(ctx, f.agent, metaFor("renew"), f.orgID, f.projectID, low.ID, lease3, 5*time.Minute)
	if err != nil {
		t.Fatalf("RenewLease: %v", err)
	}
	afterRenew := requireOptionalTimestamp(t, renewed.LeaseExpiresAt, "renewed lease_expires_at")
	if !afterRenew.After(beforeRenew) {
		t.Fatalf("renewed expiry %s not after %s", afterRenew, beforeRenew)
	}
	if renewed.LeaseID == nil || *renewed.LeaseID != lease3 || renewed.Attempts != 1 {
		t.Fatalf("renewed task mismatch: %+v", renewed)
	}
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("renew_bad"), f.orgID, f.projectID, low.ID, lease1, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RenewLease(ctx, f.human, metaFor("renew_actor"), f.orgID, f.projectID, low.ID, lease3, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("renew_blank"), f.orgID, f.projectID, low.ID, "", time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("renew_ttl"), f.orgID, f.projectID, low.ID, lease3, 0)
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	_, err = f.svc.RenewLease(ctx, f.otherActor, metaFor("renew_org"), f.orgID, f.projectID, low.ID, lease3, time.Minute)
	requireAppCode(t, err, apperr.CodeForbidden)

	// Active lease fencing on transition.
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("fence_missing"), f.orgID, f.projectID, highNew.ID, "doing", "", "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("fence_wrong"), f.orgID, f.projectID, highNew.ID, "doing", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.TransitionTask(ctx, f.human, metaFor("fence_actor"), f.orgID, f.projectID, highNew.ID, "doing", lease2, "")
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "task_transition", "task_id = $id", map[string]any{"id": highNew.ID}); n != 0 {
		t.Fatalf("failed fencing transitions wrote %d task_transition rows, want 0", n)
	}
	moved, err := f.svc.TransitionTask(ctx, f.agent, metaFor("move_ok"), f.orgID, f.projectID, highNew.ID, "doing", lease2, "starting work")
	if err != nil {
		t.Fatalf("TransitionTask with valid lease: %v", err)
	}
	if moved.Status != "doing" {
		t.Fatalf("moved status = %q, want doing", moved.Status)
	}
	if moved.LeaseID == nil || *moved.LeaseID != lease2 || moved.LeaseOwner == nil || *moved.LeaseOwner != f.agent.PrincipalID {
		t.Fatalf("active lease should remain after TransitionTask: %+v", moved)
	}
	transRows := requireRows(t, f.s, `SELECT task_id, from_status, to_status, actor_principal_id, lease_id, rationale FROM task_transition WHERE task_id = $id;`, map[string]any{"id": highNew.ID})
	if len(transRows) != 1 || transRows[0]["from_status"] != "todo" || transRows[0]["to_status"] != "doing" ||
		transRows[0]["actor_principal_id"] != f.agent.PrincipalID || transRows[0]["lease_id"] != lease2 || transRows[0]["rationale"] != "starting work" {
		t.Fatalf("task_transition row mismatch: %#v", transRows)
	}
	// Wrong lease after a valid transition still fails because the lease stayed active.
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("fence_after_move"), f.orgID, f.projectID, highNew.ID, "done", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	// Disallowed transition with the valid lease fails without writing a row.
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("move_bad"), f.orgID, f.projectID, highNew.ID, "todo", lease2, "")
	requireAppCode(t, err, apperr.CodeConflict)

	// Audit metadata includes rationale; claim, renew and transition events exist.
	auditRows := requireRows(t, f.s, `SELECT metadata_json FROM audit_event WHERE action = 'task.transition' AND resource_id = $id LIMIT 1;`, map[string]any{"id": highNew.ID})
	if len(auditRows) != 1 {
		t.Fatalf("transition audit rows = %d, want 1", len(auditRows))
	}
	var auditMeta map[string]any
	if err := json.Unmarshal([]byte(stringValue(auditRows[0]["metadata_json"])), &auditMeta); err != nil {
		t.Fatalf("decode transition audit metadata: %v", err)
	}
	if auditMeta["rationale"] != "starting work" || auditMeta["lease_id"] != lease2 {
		t.Fatalf("transition audit metadata mismatch: %#v", auditMeta)
	}
	outboxRows := requireRows(t, f.s, `SELECT payload_json FROM outbox_event WHERE event_type = 'task.transition' AND entity_id = $id LIMIT 1;`, map[string]any{"id": highNew.ID})
	if len(outboxRows) != 1 || !strings.Contains(stringValue(outboxRows[0]["payload_json"]), "starting work") {
		t.Fatalf("transition outbox mismatch: %#v", outboxRows)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.claim'", nil); n != 3 {
		t.Fatalf("outbox task.claim rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.lease.renew'", nil); n != 1 {
		t.Fatalf("outbox task.lease.renew rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}

	// Presenting a lease when the task has no lease fails and does not mutate.
	noLease := f.createTask(t, "no lease", 0)
	_, err = f.svc.TransitionTask(ctx, f.human, metaFor("stale"), f.orgID, f.projectID, noLease.ID, "doing", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.TransitionTask(ctx, f.human, metaFor("no_lease_ok"), f.orgID, f.projectID, noLease.ID, "doing", "", "manual move")
	if err != nil {
		t.Fatalf("TransitionTask without lease: %v", err)
	}
	if n := countRows(t, f.s, "task_transition", "task_id = $id", map[string]any{"id": noLease.ID}); n != 1 {
		t.Fatalf("noLease transition rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "task_transition", "task_id = $id", map[string]any{"id": highNew.ID}); n != 1 {
		t.Fatalf("highNew transition rows = %d, want 1", n)
	}
}

func TestClaimExpiryReclaimAndTransitionFencing(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "short lease", 5)

	first, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_first"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: 120 * time.Millisecond})
	if err != nil {
		t.Fatalf("ClaimTask first: %v", err)
	}
	lease1 := *first.LeaseID
	time.Sleep(250 * time.Millisecond)

	// Expired lease cannot be renewed or used to mutate.
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("renew_expired"), f.orgID, f.projectID, task.ID, lease1, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("move_expired"), f.orgID, f.projectID, task.ID, "doing", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_expired"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: lease1,
		Outcome: "PASS", Summary: "expired", Evidence: []string{"log"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("expired lease mutation wrote %d transitions, want 0", n)
	}

	// Reclaim by another principal overwrites the lease and increments attempts.
	second, err := f.svc.ClaimTask(ctx, f.human, metaFor("reclaim"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("ClaimTask reclaim: %v", err)
	}
	lease2 := *second.LeaseID
	if lease2 == lease1 || second.Attempts != 2 {
		t.Fatalf("reclaim lease/attempts mismatch: lease same=%v attempts=%d", lease2 == lease1, second.Attempts)
	}
	if second.LeaseOwner == nil || *second.LeaseOwner != f.human.PrincipalID {
		t.Fatalf("reclaim owner = %+v, want human", second.LeaseOwner)
	}

	// The stale lease can never mutate after reclaim.
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("stale_move"), f.orgID, f.projectID, task.ID, "doing", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RenewLease(ctx, f.agent, metaFor("stale_renew"), f.orgID, f.projectID, task.ID, lease1, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("stale_handoff"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: lease1,
		Outcome: "PASS", Summary: "stale", Evidence: []string{"log"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	// Current owner with the stale lease also fails.
	_, err = f.svc.TransitionTask(ctx, f.human, metaFor("stale_owner_move"), f.orgID, f.projectID, task.ID, "doing", lease1, "")
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("stale lease mutations wrote %d transitions, want 0", n)
	}

	// Current lease works.
	moved, err := f.svc.TransitionTask(ctx, f.human, metaFor("reclaim_move"), f.orgID, f.projectID, task.ID, "doing", lease2, "reclaimed")
	if err != nil {
		t.Fatalf("TransitionTask with current lease: %v", err)
	}
	if moved.Status != "doing" || moved.Attempts != 2 {
		t.Fatalf("moved reclaimed task mismatch: %+v", moved)
	}
	// Transitioning into a terminal state with the current lease releases the lease.
	finished, err := f.svc.TransitionTask(ctx, f.human, metaFor("finish_lease"), f.orgID, f.projectID, task.ID, "done", lease2, "finished")
	if err != nil {
		t.Fatalf("TransitionTask into terminal with lease: %v", err)
	}
	if finished.Status != "done" || finished.LeaseID != nil || finished.LeaseOwner != nil || finished.LeaseExpiresAt != nil {
		t.Fatalf("terminal transition did not clear lease: %+v", finished)
	}
	_, err = f.svc.RenewLease(ctx, f.human, metaFor("renew_after_terminal"), f.orgID, f.projectID, task.ID, lease2, time.Minute)
	requireAppCode(t, err, apperr.CodeConflict)

	// Expired lease treated as lost: stale lease fails, empty lease succeeds and clears lease fields.
	task2 := f.createTask(t, "expired clear", 0)
	claimExp, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_exp"), ClaimInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task2.ID, LeaseTTL: 100 * time.Millisecond})
	if err != nil {
		t.Fatalf("ClaimTask task2: %v", err)
	}
	leaseExp := *claimExp.LeaseID
	time.Sleep(220 * time.Millisecond)
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("expired_stale"), f.orgID, f.projectID, task2.ID, "doing", leaseExp, "")
	requireAppCode(t, err, apperr.CodeConflict)
	cleared, err := f.svc.TransitionTask(ctx, f.human, metaFor("expired_clear"), f.orgID, f.projectID, task2.ID, "doing", "", "move expired")
	if err != nil {
		t.Fatalf("TransitionTask clearing expired lease: %v", err)
	}
	if cleared.Status != "doing" || cleared.LeaseID != nil || cleared.LeaseOwner != nil || cleared.LeaseExpiresAt != nil {
		t.Fatalf("expired lease was not cleared: %+v", cleared)
	}
	rows := requireRows(t, f.s, `SELECT lease_id, rationale FROM task_transition WHERE task_id = $id;`, map[string]any{"id": task2.ID})
	if len(rows) != 1 || rows[0]["lease_id"] != nil || rows[0]["rationale"] != "move expired" {
		t.Fatalf("expired-clear transition row mismatch: %#v", rows)
	}
}

func TestReorderTasksPersistsOrderAndAudits(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	first := f.createTask(t, "first", 0)
	second := f.createTask(t, "second", 0)
	third := f.createTask(t, "third", 0)

	if err := f.svc.ReorderTasks(ctx, f.human, metaFor("reorder"), ReorderTasksInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Items: []TaskPosition{
			{TaskID: third.ID, Position: 0},
			{TaskID: first.ID, Position: 1},
			{TaskID: second.ID, Position: 2},
		},
	}); err != nil {
		t.Fatalf("ReorderTasks: %v", err)
	}
	list, err := f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks after reorder: %v", err)
	}
	if len(list) != 3 || list[0].ID != third.ID || list[1].ID != first.ID || list[2].ID != second.ID {
		t.Fatalf("reordered tasks = %+v", list)
	}
	if list[0].Position != 0 || list[1].Position != 1 || list[2].Position != 2 {
		t.Fatalf("reordered positions = %d,%d,%d", list[0].Position, list[1].Position, list[2].Position)
	}

	fourth := f.createTask(t, "fourth", 0)
	list, err = f.svc.ListTasks(ctx, f.human, f.orgID, f.projectID, TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks after new task: %v", err)
	}
	if len(list) != 4 || list[3].ID != fourth.ID {
		t.Fatalf("new task should append at end: %+v", list)
	}

	for _, tc := range []struct {
		name  string
		items []TaskPosition
		code  apperr.Code
	}{
		{name: "empty", items: nil, code: apperr.CodeInvalidArgument},
		{name: "duplicate", items: []TaskPosition{{TaskID: first.ID, Position: 0}, {TaskID: first.ID, Position: 1}}, code: apperr.CodeInvalidArgument},
		{name: "negative", items: []TaskPosition{{TaskID: first.ID, Position: -1}}, code: apperr.CodeInvalidArgument},
		{name: "unknown task", items: []TaskPosition{{TaskID: mustID(t, id.PrefixTask), Position: 0}}, code: apperr.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := f.svc.ReorderTasks(ctx, f.human, metaFor("reorder_bad"), ReorderTasksInput{
				OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Items: tc.items,
			})
			requireAppCode(t, err, tc.code)
		})
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.reorder'", nil); n != 1 {
		t.Fatalf("task.reorder audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.reorder'", nil); n != 1 {
		t.Fatalf("task.reorder outbox rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
