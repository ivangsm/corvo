package work

import (
	"math"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/id"
)

func TestProjectStatsEmptyAndScoping(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	stats, err := f.svc.ProjectStats(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ProjectStats empty: %v", err)
	}
	if stats.ProjectID != f.projectID || stats.TasksTotal != 0 || stats.ClaimedTasks != 0 || stats.StuckLeaseTasks != 0 ||
		stats.TrackedSecondsHuman != 0 || stats.TrackedSecondsAgent != 0 || stats.HandoffsTotal != 0 ||
		stats.TransitionsTotal != 0 || stats.AvgCycleSeconds != 0 {
		t.Fatalf("empty stats mismatch: %+v", stats)
	}
	if stats.TasksByStatus == nil || len(stats.TasksByStatus) != 0 {
		t.Fatalf("empty TasksByStatus = %#v, want non-nil empty", stats.TasksByStatus)
	}
	if stats.TasksByPriority == nil || len(stats.TasksByPriority) != 0 {
		t.Fatalf("empty TasksByPriority = %#v, want non-nil empty", stats.TasksByPriority)
	}

	_, err = f.svc.ProjectStats(ctx, f.otherActor, f.orgID, f.projectID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ProjectStats(ctx, f.human, f.otherOrgID, f.projectID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ProjectStats(ctx, f.human, f.orgID, mustID(t, id.PrefixProject))
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ProjectStats(ctx, f.human, f.orgID, f.otherProj)
	requireAppCode(t, err, apperr.CodeNotFound)

	otherStats, err := f.svc.ProjectStats(ctx, f.otherActor, f.otherOrgID, f.otherProj)
	if err != nil {
		t.Fatalf("ProjectStats other project: %v", err)
	}
	if otherStats.ProjectID != f.otherProj || otherStats.TasksTotal != 0 || otherStats.TasksByStatus == nil {
		t.Fatalf("other project empty stats mismatch: %+v", otherStats)
	}
}

func TestProjectStatsDerived(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	// Noise in a second project of the same org to prove project isolation.
	secondProject := mustID(t, id.PrefixProject)
	if err := f.s.Exec(ctx, `CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Second';`,
		map[string]any{"id": secondProject, "org_id": f.orgID, "workspace_id": f.wsID}); err != nil {
		t.Fatalf("create second project: %v", err)
	}
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("noise_wf"), f.orgID, f.wsID, secondProject, "Noise", standardDefinition()); err != nil {
		t.Fatalf("create noise workflow: %v", err)
	}
	noiseTask, err := f.svc.CreateTask(ctx, f.human, metaFor("noise_task"), CreateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: secondProject, Title: "Noise task", Priority: 99,
	})
	if err != nil {
		t.Fatalf("create noise task: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("noise_move"), f.orgID, secondProject, noiseTask.ID, "doing", "", ""); err != nil {
		t.Fatalf("noise transition: %v", err)
	}
	if _, err := f.svc.ClaimTask(ctx, f.agent, metaFor("noise_claim"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: secondProject, TaskID: noiseTask.ID, LeaseTTL: time.Minute,
	}); err != nil {
		t.Fatalf("noise claim: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("noise_time_h"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: secondProject, TaskID: noiseTask.ID, DurationSeconds: 999,
	}); err != nil {
		t.Fatalf("noise human time: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("noise_time_a"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: secondProject, TaskID: noiseTask.ID, DurationSeconds: 888,
	}); err != nil {
		t.Fatalf("noise agent time: %v", err)
	}

	t1 := f.createTask(t, "t1", 10)
	t2 := f.createTask(t, "t2", 5)
	t3 := f.createTask(t, "t3", 5)
	t4, err := f.svc.CreateTask(ctx, f.human, metaFor("t4"), CreateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "t4", ParentTaskID: t1.ID,
	})
	if err != nil {
		t.Fatalf("create t4: %v", err)
	}
	if t4.ParentTaskID == nil || *t4.ParentTaskID != t1.ID {
		t.Fatalf("t4 parent mismatch: %+v", t4)
	}

	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("t1_doing"), f.orgID, f.projectID, t1.ID, "doing", "", "start"); err != nil {
		t.Fatalf("t1 todo->doing: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("t2_doing"), f.orgID, f.projectID, t2.ID, "doing", "", "start"); err != nil {
		t.Fatalf("t2 todo->doing: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("t2_done"), f.orgID, f.projectID, t2.ID, "done", "", "finish"); err != nil {
		t.Fatalf("t2 doing->done: %v", err)
	}

	claimT1, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_t1"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t1.ID, LeaseTTL: 2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("claim t1: %v", err)
	}
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("t1_handoff"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t1.ID, LeaseID: *claimT1.LeaseID,
		Outcome: "PASS", Summary: "work in progress", Evidence: []string{"note:progress"}, Complete: false,
	}); err != nil {
		t.Fatalf("incomplete handoff t1: %v", err)
	}
	if _, err := f.svc.ClaimTask(ctx, f.human, metaFor("claim_t3_expire"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t3.ID, LeaseTTL: 80 * time.Millisecond,
	}); err != nil {
		t.Fatalf("claim t3: %v", err)
	}
	time.Sleep(200 * time.Millisecond)

	if _, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("time_h1"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t1.ID, DurationSeconds: 120,
	}); err != nil {
		t.Fatalf("add human time 120: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("time_h2"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, DurationSeconds: 30,
	}); err != nil {
		t.Fatalf("add human time 30: %v", err)
	}
	explicitStart := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	if _, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("time_a1"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t2.ID, DurationSeconds: 60, StartedAt: &explicitStart,
	}); err != nil {
		t.Fatalf("add agent time 60: %v", err)
	}

	auditBefore := countRows(t, f.s, "audit_event", "project_id = $project_id", map[string]any{"project_id": f.projectID})
	outboxBefore := countRows(t, f.s, "outbox_event", "project_id = $project_id", map[string]any{"project_id": f.projectID})
	stats, err := f.svc.ProjectStats(ctx, f.agent, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ProjectStats derived: %v", err)
	}
	if stats.ProjectID != f.projectID {
		t.Fatalf("stats project ID = %q, want %q", stats.ProjectID, f.projectID)
	}
	if stats.TasksTotal != 4 {
		t.Fatalf("TasksTotal = %d, want 4", stats.TasksTotal)
	}
	wantStatus := map[string]int{"todo": 2, "doing": 1, "done": 1}
	if len(stats.TasksByStatus) != len(wantStatus) {
		t.Fatalf("TasksByStatus = %#v, want %#v", stats.TasksByStatus, wantStatus)
	}
	for status, want := range wantStatus {
		if stats.TasksByStatus[status] != want {
			t.Fatalf("TasksByStatus[%s] = %d, want %d (all=%#v)", status, stats.TasksByStatus[status], want, stats.TasksByStatus)
		}
	}
	wantPriority := map[string]int{"10": 1, "5": 2, "0": 1}
	if len(stats.TasksByPriority) != len(wantPriority) {
		t.Fatalf("TasksByPriority = %#v, want %#v", stats.TasksByPriority, wantPriority)
	}
	for priority, want := range wantPriority {
		if stats.TasksByPriority[priority] != want {
			t.Fatalf("TasksByPriority[%s] = %d, want %d (all=%#v)", priority, stats.TasksByPriority[priority], want, stats.TasksByPriority)
		}
	}
	if stats.ClaimedTasks != 1 {
		t.Fatalf("ClaimedTasks = %d, want 1 (t1 active lease)", stats.ClaimedTasks)
	}
	if stats.StuckLeaseTasks != 1 {
		t.Fatalf("StuckLeaseTasks = %d, want 1 (t3 expired lease)", stats.StuckLeaseTasks)
	}
	if stats.TrackedSecondsHuman != 150 || stats.TrackedSecondsAgent != 60 {
		t.Fatalf("TrackedSeconds = human %d agent %d, want 150/60", stats.TrackedSecondsHuman, stats.TrackedSecondsAgent)
	}
	if stats.HandoffsTotal != 1 {
		t.Fatalf("HandoffsTotal = %d, want 1", stats.HandoffsTotal)
	}
	if stats.TransitionsTotal != 3 {
		t.Fatalf("TransitionsTotal = %d, want 3", stats.TransitionsTotal)
	}

	// AvgCycleSeconds is measured from task creation to first terminal transition (t2 only).
	expectedCycle := expectedAvgCycle(t, f, t2.ID)
	if expectedCycle <= 0 {
		t.Fatalf("expected t2 cycle seconds > 0, got %v", expectedCycle)
	}
	if math.Abs(stats.AvgCycleSeconds-expectedCycle) > 1e-6 {
		t.Fatalf("AvgCycleSeconds = %v, want %v", stats.AvgCycleSeconds, expectedCycle)
	}

	// Stats reads do not write domain/audit/outbox rows.
	if got := countRows(t, f.s, "audit_event", "project_id = $project_id", map[string]any{"project_id": f.projectID}); got != auditBefore {
		t.Fatalf("ProjectStats wrote audit rows: %d -> %d", auditBefore, got)
	}
	if got := countRows(t, f.s, "outbox_event", "project_id = $project_id", map[string]any{"project_id": f.projectID}); got != outboxBefore {
		t.Fatalf("ProjectStats wrote outbox rows: %d -> %d", outboxBefore, got)
	}

	// Complete t1 via handoff and add another agent time entry; stats update.
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("t1_complete"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: t1.ID, LeaseID: *claimT1.LeaseID,
		Outcome: "DONE", Summary: "t1 finished", Evidence: []string{"tests:pass"}, Complete: true, ToStatus: "done",
	}); err != nil {
		t.Fatalf("complete handoff t1: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("time_a2"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, DurationSeconds: 40,
	}); err != nil {
		t.Fatalf("add agent time 40: %v", err)
	}
	updated, err := f.svc.ProjectStats(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ProjectStats updated: %v", err)
	}
	if updated.TasksTotal != 4 {
		t.Fatalf("updated TasksTotal = %d, want 4", updated.TasksTotal)
	}
	if updated.TasksByStatus["todo"] != 2 || updated.TasksByStatus["done"] != 2 || updated.TasksByStatus["doing"] != 0 {
		t.Fatalf("updated TasksByStatus = %#v, want todo2/done2", updated.TasksByStatus)
	}
	if _, exists := updated.TasksByStatus["doing"]; exists {
		t.Fatalf("updated TasksByStatus unexpectedly includes zero-count doing: %#v", updated.TasksByStatus)
	}
	if updated.ClaimedTasks != 0 || updated.StuckLeaseTasks != 1 {
		t.Fatalf("updated lease stats = claimed %d stuck %d, want 0/1", updated.ClaimedTasks, updated.StuckLeaseTasks)
	}
	if updated.TrackedSecondsHuman != 150 || updated.TrackedSecondsAgent != 100 {
		t.Fatalf("updated tracked = human %d agent %d, want 150/100", updated.TrackedSecondsHuman, updated.TrackedSecondsAgent)
	}
	if updated.HandoffsTotal != 2 || updated.TransitionsTotal != 4 {
		t.Fatalf("updated handoffs/transitions = %d/%d, want 2/4", updated.HandoffsTotal, updated.TransitionsTotal)
	}
	expectedUpdatedCycle := expectedAvgCycle(t, f, t1.ID, t2.ID)
	if math.Abs(updated.AvgCycleSeconds-expectedUpdatedCycle) > 1e-6 {
		t.Fatalf("updated AvgCycleSeconds = %v, want %v", updated.AvgCycleSeconds, expectedUpdatedCycle)
	}
	if updated.TasksByPriority["0"] != 1 {
		t.Fatalf("updated TasksByPriority = %#v, want 0:1", updated.TasksByPriority)
	}
}

// expectedAvgCycle computes the expected mean cycle seconds from persisted
// task and transition timestamps for the given completed task IDs.
func expectedAvgCycle(t *testing.T, f *fixture, taskIDs ...string) float64 {
	t.Helper()
	sum := 0.0
	count := 0
	for _, taskID := range taskIDs {
		taskRows := requireRows(t, f.s, `SELECT type::string(created_at) AS created_at FROM task WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": taskID})
		if len(taskRows) != 1 {
			t.Fatalf("task %s not found for expected cycle", taskID)
		}
		createdAt, err := time.Parse(time.RFC3339Nano, stringValue(taskRows[0]["created_at"]))
		if err != nil {
			t.Fatalf("parse task created_at: %v", err)
		}
		transRows := requireRows(t, f.s, `SELECT type::string(created_at) AS created_at FROM task_transition WHERE task_id = $id AND to_status = 'done' ORDER BY created_at ASC, id ASC LIMIT 1;`, map[string]any{"id": taskID})
		if len(transRows) != 1 {
			t.Fatalf("terminal transition for %s not found", taskID)
		}
		doneAt, err := time.Parse(time.RFC3339Nano, stringValue(transRows[0]["created_at"]))
		if err != nil {
			t.Fatalf("parse transition created_at: %v", err)
		}
		sum += doneAt.Sub(createdAt).Seconds()
		count++
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}
