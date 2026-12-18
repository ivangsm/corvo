package work

import (
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestCreateTaskInitialStateWIPLimit(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	def := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo", WIPLimit: intPtr(1)},
			{Name: "done"},
		},
		Transitions: []TransitionDef{{From: "todo", To: "done"}},
	}
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_initial_wip"), f.orgID, f.wsID, f.projectID, "WIP initial", def); err != nil {
		t.Fatalf("CreateOrUpdateWorkflow: %v", err)
	}
	first := f.createTask(t, "first", 0)
	_, err := f.svc.CreateTask(ctx, f.human, metaFor("second_blocked"), CreateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "second",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "task", "org_id = $org_id AND project_id = $project_id", map[string]any{"org_id": f.orgID, "project_id": f.projectID}); n != 1 {
		t.Fatalf("task rows after blocked initial WIP create = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.create' AND resource_id = $id", map[string]any{"id": first.ID}); n != 1 {
		t.Fatalf("first task audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.create'", nil); n != 1 {
		t.Fatalf("task.create audit rows after rollback = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	// Transitioning the task out frees the initial state WIP slot.
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("first_done"), f.orgID, f.projectID, first.ID, "done", "", ""); err != nil {
		t.Fatalf("TransitionTask first: %v", err)
	}
	if _, err := f.svc.CreateTask(ctx, f.human, metaFor("second_ok"), CreateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Title: "second",
	}); err != nil {
		t.Fatalf("CreateTask after freeing initial WIP slot: %v", err)
	}
}

func TestWIPLimitEnforcedAcrossWorkflowVersions(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	oldA := f.createTask(t, "old-a", 0)
	oldB := f.createTask(t, "old-b", 0)
	oldC := f.createTask(t, "old-c", 0)

	v2 := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "doing", WIPLimit: intPtr(1)},
			{Name: "done"},
		},
		Transitions: []TransitionDef{
			{From: "todo", To: "doing"},
			{From: "doing", To: "done"},
		},
	}
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("v2_wip"), f.orgID, f.wsID, f.projectID, "V2 WIP", v2); err != nil {
		t.Fatalf("update workflow v2: %v", err)
	}

	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("old_a_move"), f.orgID, f.projectID, oldA.ID, "doing", "", ""); err != nil {
		t.Fatalf("first old task into doing: %v", err)
	}
	_, err := f.svc.TransitionTask(ctx, f.human, metaFor("old_b_move"), f.orgID, f.projectID, oldB.ID, "doing", "", "")
	requireAppCode(t, err, apperr.CodeConflict)
	if ae, ok := apperr.As(err); !ok || ae.Message != `WIP limit reached for state "doing"` {
		t.Fatalf("old task transition WIP error = %v", err)
	}

	claim, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_old_c"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: oldC.ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask oldC: %v", err)
	}
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("old_c_handoff_wip"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: oldC.ID,
		LeaseID: *claim.LeaseID, Outcome: "DONE", Summary: "blocked by current WIP", Evidence: []string{"tests:pass"},
		Complete: true, ToStatus: "doing",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "handoff", "", nil); n != 0 {
		t.Fatalf("WIP-blocked handoff rows = %d, want 0", n)
	}
	if n := countRows(t, f.s, "task_transition", "project_id = $project_id AND to_status = 'doing'", map[string]any{"project_id": f.projectID}); n != 1 {
		t.Fatalf("task_transition to doing rows = %d, want 1", n)
	}
	reloaded, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, oldC.ID)
	if err != nil {
		t.Fatalf("GetTask oldC: %v", err)
	}
	if reloaded.Status != "todo" || reloaded.LeaseID == nil || *reloaded.LeaseID != *claim.LeaseID {
		t.Fatalf("oldC mutated by WIP-blocked handoff: %+v", reloaded)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestTransitionAndHandoffLeaseFencing(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "fenced task", 0)

	claim, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_fencing"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	lease := *claim.LeaseID
	fakeLease := mustID(t, prefixLease)

	// Fake, missing, and foreign leases are rejected before any transition.
	for _, tc := range []struct {
		name  string
		actor events.Actor
		lease string
	}{
		{name: "fake lease", actor: f.agent, lease: fakeLease},
		{name: "missing lease", actor: f.agent, lease: ""},
		{name: "foreign owner", actor: f.human, lease: lease},
	} {
		_, err := f.svc.TransitionTask(ctx, tc.actor, metaFor("transition_"+tc.name), f.orgID, f.projectID, task.ID, "doing", tc.lease, "")
		requireAppCode(t, err, apperr.CodeConflict)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("rejected transitions wrote %d rows, want 0", n)
	}
	valid, err := f.svc.TransitionTask(ctx, f.agent, metaFor("transition_valid"), f.orgID, f.projectID, task.ID, "doing", lease, "ok")
	if err != nil {
		t.Fatalf("valid TransitionTask: %v", err)
	}
	if valid.Status != "doing" || valid.LeaseID == nil || *valid.LeaseID != lease || valid.LeaseOwner == nil || *valid.LeaseOwner != f.agent.PrincipalID {
		t.Fatalf("valid transitioned task mismatch: %+v", valid)
	}

	// Complete=false handoffs fence the presented lease and owner too.
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_fake"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: fakeLease,
		Outcome: "PASS", Summary: "fake lease", Evidence: []string{"tests:pass"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RecordHandoff(ctx, f.human, metaFor("handoff_foreign"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: lease,
		Outcome: "PASS", Summary: "foreign owner", Evidence: []string{"tests:pass"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "handoff", "", nil); n != 0 {
		t.Fatalf("rejected handoffs wrote %d rows, want 0", n)
	}
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_valid_incomplete"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseID: lease,
		Outcome: "PASS", Summary: "valid in progress", Evidence: []string{"tests:pass"}, Complete: false,
	}); err != nil {
		t.Fatalf("valid incomplete handoff: %v", err)
	}
	if n := countRows(t, f.s, "handoff", "task_id = $id", map[string]any{"id": task.ID}); n != 1 {
		t.Fatalf("handoff rows = %d, want 1", n)
	}
	afterHandoff, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after handoff: %v", err)
	}
	if afterHandoff.Status != "doing" || afterHandoff.LeaseID == nil || *afterHandoff.LeaseID != lease ||
		afterHandoff.LeaseOwner == nil || *afterHandoff.LeaseOwner != f.agent.PrincipalID {
		t.Fatalf("incomplete handoff changed status/lease: %+v", afterHandoff)
	}

	// Expired leases are rejected for both transitions and handoffs.
	expiring := f.createTask(t, "expiring", 0)
	shortClaim, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_expiring"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: expiring.ID, LeaseTTL: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("ClaimTask expiring: %v", err)
	}
	time.Sleep(220 * time.Millisecond)
	_, err = f.svc.TransitionTask(ctx, f.agent, metaFor("transition_expired"), f.orgID, f.projectID, expiring.ID, "doing", *shortClaim.LeaseID, "")
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_expired"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: expiring.ID, LeaseID: *shortClaim.LeaseID,
		Outcome: "PASS", Summary: "expired lease", Evidence: []string{"tests:pass"}, Complete: false,
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "handoff", "", nil); n != 1 {
		t.Fatalf("handoff rows after expired lease rejection = %d, want 1", n)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 1 {
		t.Fatalf("task_transition rows after rejected lease operations = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestConcurrentStartTimerSingleActive(t *testing.T) {
	f := newFixturePool(t, 16)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	const workers = 8
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := f.svc.StartTimer(ctx, f.human, metaFor(fmt.Sprintf("timer_race_%d", idx)), TimerInput{
				OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
			})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	successes, conflicts := 0, 0
	for err := range errs {
		if err == nil {
			successes++
			continue
		}
		requireAppCode(t, err, apperr.CodeConflict)
		conflicts++
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("concurrent StartTimer successes=%d conflicts=%d, want 1/%d", successes, conflicts, workers-1)
	}
	activeRows := requireRows(t, f.s,
		`SELECT record::id(id) AS id FROM time_entry
			WHERE org_id = $org_id AND project_id = $project_id AND actor_principal_id = $actor_id AND ended_at = NONE;`,
		map[string]any{"org_id": f.orgID, "project_id": f.projectID, "actor_id": f.human.PrincipalID})
	if len(activeRows) != 1 {
		t.Fatalf("active timer rows = %d, want 1", len(activeRows))
	}
	winnerID := stringValue(activeRows[0]["id"])
	if n := countRows(t, f.s, "audit_event", "action = 'time.timer.start'", nil); n != 1 {
		t.Fatalf("audit time.timer.start rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'time.timer.start'", nil); n != 1 {
		t.Fatalf("outbox time.timer.start rows = %d, want 1", n)
	}
	if _, err := f.svc.StopTimer(ctx, f.human, metaFor("timer_race_stop"), f.orgID, f.projectID, winnerID); err != nil {
		t.Fatalf("StopTimer winner: %v", err)
	}
	if _, err := f.svc.StartTimer(ctx, f.human, metaFor("timer_after_stop"), TimerInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
	}); err != nil {
		t.Fatalf("StartTimer after stop: %v", err)
	}
	if n := countRows(t, f.s, "time_entry", "actor_principal_id = $actor_id AND ended_at = NONE", map[string]any{"actor_id": f.human.PrincipalID}); n != 1 {
		t.Fatalf("active timers after stop/restart = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestProjectStatsVariedAggregations(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	tasks := make([]Task, 3)
	for i, priority := range []int{2, 2, 1} {
		tasks[i] = f.createTask(t, fmt.Sprintf("stats-varied-%d", i), priority)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("stats_t1_doing"), f.orgID, f.projectID, tasks[0].ID, "doing", "", ""); err != nil {
		t.Fatalf("transition t1: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("stats_t2_doing"), f.orgID, f.projectID, tasks[1].ID, "doing", "", ""); err != nil {
		t.Fatalf("transition t2: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("stats_t3_doing"), f.orgID, f.projectID, tasks[2].ID, "doing", "", ""); err != nil {
		t.Fatalf("transition t3 doing: %v", err)
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("stats_t3_done"), f.orgID, f.projectID, tasks[2].ID, "done", "", ""); err != nil {
		t.Fatalf("transition t3 done: %v", err)
	}
	claimed, err := f.svc.ClaimTask(ctx, f.agent, metaFor("stats_claim"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: tasks[0].ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("claim t1: %v", err)
	}
	if _, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("stats_handoff"), HandoffInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: tasks[0].ID, LeaseID: *claimed.LeaseID,
		Outcome: "PASS", Summary: "stats handoff", Evidence: []string{"tests:pass"}, Complete: false,
	}); err != nil {
		t.Fatalf("handoff t1: %v", err)
	}
	if _, err := f.svc.ClaimTask(ctx, f.human, metaFor("stats_claim_expire"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: tasks[1].ID, LeaseTTL: 80 * time.Millisecond,
	}); err != nil {
		t.Fatalf("claim t2: %v", err)
	}
	time.Sleep(180 * time.Millisecond)
	if _, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("stats_time_h1"), TimeEntryInput{
		OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 25,
	}); err != nil {
		t.Fatalf("human time 1: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("stats_time_h2"), TimeEntryInput{
		OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 35,
	}); err != nil {
		t.Fatalf("human time 2: %v", err)
	}
	if _, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("stats_time_a1"), TimeEntryInput{
		OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 15,
	}); err != nil {
		t.Fatalf("agent time: %v", err)
	}

	stats, err := f.svc.ProjectStats(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ProjectStats: %v", err)
	}
	if stats.TasksTotal != 3 || stats.TasksByStatus["doing"] != 2 || stats.TasksByStatus["done"] != 1 ||
		stats.TasksByPriority["2"] != 2 || stats.TasksByPriority["1"] != 1 {
		t.Fatalf("varied task aggregates mismatch: %+v", stats)
	}
	if _, exists := stats.TasksByStatus["todo"]; exists {
		t.Fatalf("zero-count todo status present: %+v", stats.TasksByStatus)
	}
	if stats.ClaimedTasks != 1 || stats.StuckLeaseTasks != 1 {
		t.Fatalf("lease aggregates = claimed %d stuck %d, want 1/1", stats.ClaimedTasks, stats.StuckLeaseTasks)
	}
	if stats.TrackedSecondsHuman != 60 || stats.TrackedSecondsAgent != 15 {
		t.Fatalf("tracked aggregates = human %d agent %d, want 60/15", stats.TrackedSecondsHuman, stats.TrackedSecondsAgent)
	}
	if stats.HandoffsTotal != 1 || stats.TransitionsTotal != 4 {
		t.Fatalf("handoff/transition aggregates = %d/%d, want 1/4", stats.HandoffsTotal, stats.TransitionsTotal)
	}
	expectedCycle := expectedAvgCycle(t, f, tasks[2].ID)
	if math.Abs(stats.AvgCycleSeconds-expectedCycle) > 1e-6 {
		t.Fatalf("AvgCycleSeconds = %v, want %v", stats.AvgCycleSeconds, expectedCycle)
	}
}
