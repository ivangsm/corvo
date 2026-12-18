package memory

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

type storeCallResult struct {
	label string
	res   StoreResult
	err   error
}

func TestStoreConcurrentUpdatesExactlyOneWinnerPerRound(t *testing.T) {
	svc, s := newTestService(t, 8)
	ctx := testContext(t)
	f := seedTenant(t, s)

	current, err := svc.Store(ctx, f.Actor, metaFor("concurrent_create"), baseStoreInput(f, "concurrent/key", "genesis", "sha256:genesis"))
	if err != nil {
		t.Fatalf("seed store: %v", err)
	}
	for round := 1; round <= 3; round++ {
		expected := current.Memory.HeadHash
		start := make(chan struct{})
		results := make(chan storeCallResult, 2)
		var wg sync.WaitGroup
		for writer := 0; writer < 2; writer++ {
			writer := writer
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				in := baseStoreInput(
					f,
					"concurrent/key",
					fmt.Sprintf("round %d writer %d\nshared line", round, writer),
					fmt.Sprintf("sha256:r%d-w%d", round, writer),
				)
				in.ExpectedParentHash = strPtr(expected)
				in.Rationale = fmt.Sprintf("round %d writer %d rationale", round, writer)
				in.AuthorPrincipalID = f.PrincipalID
				in.AuthorKind = "agent"
				res, err := svc.Store(ctx, f.Actor, metaFor(fmt.Sprintf("r%d_w%d", round, writer)), in)
				results <- storeCallResult{label: fmt.Sprintf("writer-%d", writer), res: res, err: err}
			}()
		}
		close(start)
		wg.Wait()
		close(results)

		var winner storeCallResult
		winners := 0
		stale := 0
		for r := range results {
			if r.err == nil {
				winners++
				winner = r
				continue
			}
			if !apperr.IsCode(r.err, apperr.CodeStaleRevision) {
				t.Fatalf("round %d loser %s unexpected error: %v", round, r.label, r.err)
			}
			stale++
		}
		if winners != 1 || stale != 1 {
			t.Fatalf("round %d winners=%d stale=%d, want 1 and 1", round, winners, stale)
		}
		if winner.res.Revision.Seq != round+1 || winner.res.Revision.ParentHash != expected {
			t.Fatalf("round %d winning revision = %+v", round, winner.res.Revision)
		}
		got, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "concurrent/key")
		if err != nil {
			t.Fatalf("round %d Get: %v", round, err)
		}
		if got.Content != winner.res.Memory.Content || got.HeadHash != winner.res.Revision.Hash || got.Revision != round+1 {
			t.Fatalf("round %d current head = %+v, winner = %+v", round, got, winner.res.Memory)
		}
		current = winner.res
	}

	history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "concurrent/key")
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(history) != 4 {
		t.Fatalf("history len = %d, want 4", len(history))
	}
	for i, rev := range history {
		if rev.Seq != i+1 {
			t.Fatalf("history[%d].Seq = %d, want %d", i, rev.Seq, i+1)
		}
		if i == 0 && rev.ParentHash != "" {
			t.Fatalf("genesis parent = %q", rev.ParentHash)
		}
		if i > 0 && rev.ParentHash != history[i-1].Hash {
			t.Fatalf("history[%d].ParentHash = %q, want %q", i, rev.ParentHash, history[i-1].Hash)
		}
	}
	if countRows(t, s, "memory_entry") != 1 || countRows(t, s, "memory_revision") != 4 {
		t.Fatalf("memory rows: entries=%d revisions=%d", countRows(t, s, "memory_entry"), countRows(t, s, "memory_revision"))
	}
	if countRows(t, s, "audit_event") != 4 || countRows(t, s, "outbox_event") != 4 {
		t.Fatalf("audit/outbox rows: %d/%d, want 4/4", countRows(t, s, "audit_event"), countRows(t, s, "outbox_event"))
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestStoreConcurrentCreateOneWinner(t *testing.T) {
	svc, s := newTestService(t, 8)
	ctx := testContext(t)
	f := seedTenant(t, s)

	const workers = 4
	start := make(chan struct{})
	results := make(chan storeCallResult, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			in := baseStoreInput(f, "race/key", fmt.Sprintf("creator %d", w), fmt.Sprintf("sha256:c%d", w))
			res, err := svc.Store(ctx, f.Actor, metaFor(fmt.Sprintf("create_race_%d", w)), in)
			results <- storeCallResult{label: fmt.Sprintf("creator-%d", w), res: res, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	winners := 0
	var winner storeCallResult
	for r := range results {
		if r.err == nil {
			winners++
			winner = r
			continue
		}
		if !apperr.IsCode(r.err, apperr.CodeStaleRevision) {
			t.Fatalf("create race loser %s error = %v, want stale_revision", r.label, r.err)
		}
	}
	if winners != 1 {
		t.Fatalf("create race winners = %d, want 1", winners)
	}
	if !winner.res.Created || winner.res.Revision.Seq != 1 {
		t.Fatalf("winner = %+v", winner.res)
	}
	if countRows(t, s, "memory_entry") != 1 || countRows(t, s, "memory_revision") != 1 ||
		countRows(t, s, "anchor") != 1 {
		t.Fatalf("rows after create race: entries=%d revisions=%d anchors=%d",
			countRows(t, s, "memory_entry"), countRows(t, s, "memory_revision"), countRows(t, s, "anchor"))
	}
	if countRows(t, s, "audit_event") != 1 || countRows(t, s, "outbox_event") != 1 {
		t.Fatalf("audit/outbox after create race: %d/%d", countRows(t, s, "audit_event"), countRows(t, s, "outbox_event"))
	}
	history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "race/key")
	if err != nil || len(history) != 1 || history[0].Hash != winner.res.Revision.Hash {
		t.Fatalf("history after create race = %+v, %v", history, err)
	}
}

func TestStoreConcurrentForcedUpdatesStayContiguous(t *testing.T) {
	svc, s := newTestService(t, 8)
	ctx := testContext(t)
	f := seedTenant(t, s)
	if _, err := svc.Store(ctx, f.Actor, metaFor("forced_seed"), baseStoreInput(f, "forced/race", "v0", "sha256:v0")); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	const workers = 3
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			in := baseStoreInput(f, "forced/race", fmt.Sprintf("forced %d", w), fmt.Sprintf("sha256:f%d", w))
			in.Forced = true
			_, err := svc.Store(ctx, f.Actor, metaFor(fmt.Sprintf("forced_race_%d", w)), in)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("forced concurrent store failed: %v", err)
		}
	}
	history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "forced/race")
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(history) != workers+1 {
		t.Fatalf("history len = %d, want %d", len(history), workers+1)
	}
	for i := 1; i < len(history); i++ {
		if !history[i].Forced || history[i].Seq != i+1 || history[i].ParentHash != history[i-1].Hash {
			t.Fatalf("history[%d] = %+v", i, history[i])
		}
	}
	// Give the context a chance to observe any goroutine completion issues.
	select {
	case <-ctx.Done():
		t.Fatalf("context expired during concurrency test: %v", ctx.Err())
	case <-time.After(time.Millisecond):
	}
}
