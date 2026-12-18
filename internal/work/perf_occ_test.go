package work

import (
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestConcurrentTransitionOCCAndLeaseFencing(t *testing.T) {
	f := newFixturePool(t, 16)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "occ task", 0)
	claim, err := f.svc.ClaimTask(ctx, f.agent, metaFor("occ_claim"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	lease := *claim.LeaseID
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := f.svc.TransitionTask(ctx, f.agent, metaFor("occ_transition"), f.orgID, f.projectID, task.ID, "doing", lease, "")
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	successes, conflicts := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case apperr.IsCode(err, apperr.CodeConflict):
			conflicts++
		default:
			t.Fatalf("unexpected transition error: %v", err)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("transition outcomes = successes %d conflicts %d, want 1/%d", successes, conflicts, workers-1)
	}
	if n := countRows(t, f.s, "task_transition", "task_id = $id", map[string]any{"id": task.ID}); n != 1 {
		t.Fatalf("task_transition rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'task.transition' AND resource_id = $id", map[string]any{"id": task.ID}); n != 1 {
		t.Fatalf("task.transition audit rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
