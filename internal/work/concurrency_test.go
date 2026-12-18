package work

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestConcurrentClaimsUnique(t *testing.T) {
	f := newFixturePool(t, 16)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	const (
		taskCount = 100
		workers   = 16
	)
	for i := 0; i < taskCount; i++ {
		f.createTask(t, fmt.Sprintf("claim-task-%03d", i), i%5)
	}

	claimed := make(chan Task, taskCount)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for {
				task, err := f.svc.ClaimTask(ctx, f.agent, metaFor(fmt.Sprintf("claim_worker_%d", worker)), ClaimInput{
					OrgID:       f.orgID,
					WorkspaceID: f.wsID,
					ProjectID:   f.projectID,
					LeaseTTL:    time.Minute,
				})
				if err != nil {
					if ae, ok := apperr.As(err); ok && ae.Code == apperr.CodeConflict && ae.Message == "no claimable task available" {
						return
					}
					errCh <- fmt.Errorf("worker %d: %w", worker, err)
					return
				}
				claimed <- task
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(claimed)
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent ClaimTask failed: %v", err)
	}
	seenTask := make(map[string]bool)
	seenLease := make(map[string]bool)
	for task := range claimed {
		if seenTask[task.ID] {
			t.Fatalf("task %s claimed more than once", task.ID)
		}
		seenTask[task.ID] = true
		if task.LeaseID == nil || *task.LeaseID == "" {
			t.Fatalf("task %s claimed without lease", task.ID)
		}
		if seenLease[*task.LeaseID] {
			t.Fatalf("lease %s reused across claims", *task.LeaseID)
		}
		seenLease[*task.LeaseID] = true
		if task.Attempts != 1 {
			t.Fatalf("task %s attempts = %d, want 1", task.ID, task.Attempts)
		}
		if task.LeaseOwner == nil || *task.LeaseOwner != f.agent.PrincipalID {
			t.Fatalf("task %s lease owner mismatch: %+v", task.ID, task.LeaseOwner)
		}
	}
	if len(seenTask) != taskCount {
		t.Fatalf("claimed %d distinct tasks, want %d", len(seenTask), taskCount)
	}
	rows := requireRows(t, f.s, `SELECT count() AS total FROM task WHERE org_id = $org_id AND project_id = $project_id AND lease_id != NONE AND attempts = 1 GROUP ALL;`,
		map[string]any{"org_id": f.orgID, "project_id": f.projectID})
	if len(rows) != 1 {
		t.Fatalf("claimed task count rows = %#v", rows)
	}
	if total, _ := intValue(rows[0]["total"]); total != taskCount {
		t.Fatalf("persisted claimed tasks = %d, want %d", total, taskCount)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.claim'", nil); n != taskCount {
		t.Fatalf("audit task.claim rows = %d, want %d", n, taskCount)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestConcurrentExpiredLeaseReclaimSingleWinner(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "reclaim race", 0)
	first, err := f.svc.ClaimTask(ctx, f.agent, metaFor("first_claim"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("initial claim: %v", err)
	}
	time.Sleep(220 * time.Millisecond)

	const contenders = 8
	start := make(chan struct{})
	type result struct {
		task Task
		err  error
	}
	results := make(chan result, contenders)
	var wg sync.WaitGroup
	actors := []events.Actor{f.human, f.agent}
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			t, err := f.svc.ClaimTask(ctx, actors[i%2], metaFor(fmt.Sprintf("reclaim_%d", i)), ClaimInput{
				OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute,
			})
			results <- result{task: t, err: err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	var winner Task
	for res := range results {
		if res.err == nil {
			successes++
			winner = res.task
			continue
		}
		requireAppCode(t, res.err, apperr.CodeConflict)
	}
	if successes != 1 {
		t.Fatalf("expired reclaim winners = %d, want 1", successes)
	}
	if winner.Attempts != 2 {
		t.Fatalf("reclaim attempts = %d, want 2", winner.Attempts)
	}
	if winner.LeaseID == nil || *winner.LeaseID == *first.LeaseID {
		t.Fatalf("reclaim lease was not replaced: old=%v new=%v", first.LeaseID, winner.LeaseID)
	}
	reloaded, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after reclaim: %v", err)
	}
	if reloaded.LeaseID == nil || *reloaded.LeaseID != *winner.LeaseID || reloaded.Attempts != 2 ||
		reloaded.LeaseOwner == nil || *reloaded.LeaseOwner != *winner.LeaseOwner {
		t.Fatalf("reloaded task after reclaim mismatch: %+v", reloaded)
	}
	if n := countRows(t, f.s, "task_transition", "", nil); n != 0 {
		t.Fatalf("failed reclaim contenders wrote %d transitions, want 0", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.claim'", nil); n != 2 {
		t.Fatalf("audit task.claim rows = %d, want 2 (initial + single reclaim)", n)
	}
}

func TestConcurrentWIPLimitTransitions(t *testing.T) {
	f := newFixturePool(t, 12)
	ctx := testContext(t)
	def := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "doing", WIPLimit: intPtr(2)},
			{Name: "done"},
		},
		Transitions: []TransitionDef{
			{From: "todo", To: "doing"},
			{From: "doing", To: "done"},
		},
	}
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_wip"), f.orgID, f.wsID, f.projectID, "WIP", def); err != nil {
		t.Fatalf("create WIP workflow: %v", err)
	}
	const taskCount = 10
	tasks := make([]Task, 0, taskCount)
	for i := 0; i < taskCount; i++ {
		tasks = append(tasks, f.createTask(t, fmt.Sprintf("wip-task-%02d", i), 0))
	}

	start := make(chan struct{})
	results := make(chan error, taskCount)
	var wg sync.WaitGroup
	for i := 0; i < taskCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := f.svc.TransitionTask(ctx, f.human, metaFor(fmt.Sprintf("wip_move_%d", i)), f.orgID, f.projectID, tasks[i].ID, "doing", "", "move to doing")
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	conflicts := 0
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		requireAppCode(t, err, apperr.CodeConflict)
		conflicts++
	}
	if successes != 2 || conflicts != taskCount-2 {
		t.Fatalf("WIP transition results: successes=%d conflicts=%d, want 2/%d", successes, conflicts, taskCount-2)
	}

	doingCount := countRows(t, f.s, "task", "org_id = $org_id AND project_id = $project_id AND status = 'doing'", map[string]any{"org_id": f.orgID, "project_id": f.projectID})
	todoCount := countRows(t, f.s, "task", "org_id = $org_id AND project_id = $project_id AND status = 'todo'", map[string]any{"org_id": f.orgID, "project_id": f.projectID})
	if doingCount != 2 || todoCount != taskCount-2 {
		t.Fatalf("persisted WIP statuses: doing=%d todo=%d, want 2/%d", doingCount, todoCount, taskCount-2)
	}
	if n := countRows(t, f.s, "task_transition", "org_id = $org_id AND project_id = $project_id AND to_status = 'doing'", map[string]any{"org_id": f.orgID, "project_id": f.projectID}); n != 2 {
		t.Fatalf("task_transition to doing rows = %d, want 2", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestConcurrentWorkflowUpdatesSerializeVersions(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	base := f.createStandardWorkflow(t)
	if base.Version != 1 {
		t.Fatalf("base version = %d, want 1", base.Version)
	}
	const updaters = 8
	start := make(chan struct{})
	errs := make(chan error, updaters)
	var wg sync.WaitGroup
	for i := 0; i < updaters; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			def := standardDefinition()
			def.States = append(def.States, StateDef{Name: fmt.Sprintf("extra_%d", i)})
			_, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor(fmt.Sprintf("wf_update_%d", i)), f.orgID, f.wsID, f.projectID, fmt.Sprintf("W%d", i), def)
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent workflow update failed: %v", err)
		}
	}
	final, err := f.svc.GetWorkflow(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("GetWorkflow final: %v", err)
	}
	if final.Version != 1+updaters {
		t.Fatalf("final workflow version = %d, want %d", final.Version, 1+updaters)
	}
	if n := countRows(t, f.s, "workflow_version", "workflow_id = $id", map[string]any{"id": base.ID}); n != 1+updaters {
		t.Fatalf("workflow_version rows = %d, want %d", n, 1+updaters)
	}
}
