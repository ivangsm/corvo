package events

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

func TestRecordManyTxAssignsContiguousSequences(t *testing.T) {
	s := newTestStore(t, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	orgID := mustID(t, id.PrefixOrganization)
	projectID := mustID(t, id.PrefixProject)
	w := NewWriter()
	var results []RecordResult
	err := s.OrgTx(ctx, orgID, func(tx *store.Tx) error {
		var err error
		results, err = w.RecordManyTx(ctx, tx, []RecordParams{
			{
				OrgID: orgID, ProjectID: projectID, ActorPrincipalID: "prn_1", ActorKind: "human",
				Action: "batch.one", ResourceType: "task", ResourceID: "tsk_1", Outcome: "success", RequestID: "req_batch_1",
				Metadata: map[string]any{"n": 1},
				Outbox:   &OutboxInput{EventType: "batch.one", EntityType: "task", EntityID: "tsk_1", Payload: map[string]any{"n": 1}},
			},
			{
				OrgID: orgID, ProjectID: projectID, ActorPrincipalID: "prn_1", ActorKind: "human",
				Action: "batch.two", ResourceType: "task", ResourceID: "tsk_1", Outcome: "success", RequestID: "req_batch_2",
				Metadata: map[string]any{"n": 2},
				Outbox:   &OutboxInput{EventType: "batch.two", EntityType: "task", EntityID: "tsk_1", Payload: map[string]any{"n": 2}},
			},
		})
		return err
	})
	if err != nil {
		t.Fatalf("RecordManyTx: %v", err)
	}
	if len(results) != 2 || results[0].OutboxSequence != 1 || results[1].OutboxSequence != 2 {
		t.Fatalf("batch results = %+v", results)
	}
	if results[0].AuditHash == results[1].AuditHash || results[0].AuditEventID == results[1].AuditEventID {
		t.Fatalf("batch audit hashes/ids not distinct: %+v", results)
	}
	if err := VerifyChain(ctx, s, "project:"+projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	auditRows := requireRows(t, s, `SELECT chain_seq, previous_hash, action FROM audit_event WHERE chain_id = $c ORDER BY chain_seq ASC;`, map[string]any{"c": "project:" + projectID})
	if len(auditRows) != 2 {
		t.Fatalf("audit rows = %d, want 2", len(auditRows))
	}
	if stringValue(auditRows[1]["previous_hash"]) != results[0].AuditHash {
		t.Fatalf("second event previous_hash = %q, want %q", stringValue(auditRows[1]["previous_hash"]), results[0].AuditHash)
	}
	outboxRows := requireRows(t, s, `SELECT sequence FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`, map[string]any{"org": orgID})
	if len(outboxRows) != 2 {
		t.Fatalf("outbox rows = %d, want 2", len(outboxRows))
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox seq[%d] = %v, want %d", i, row["sequence"], i+1)
		}
	}
}

func TestConcurrentOrgTxWritesContiguousOutbox(t *testing.T) {
	s := newTestStore(t, 24)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	orgID := mustID(t, id.PrefixOrganization)
	projects := []string{
		mustID(t, id.PrefixProject), mustID(t, id.PrefixProject),
		mustID(t, id.PrefixProject), mustID(t, id.PrefixProject),
	}
	w := NewWriter()
	const workers = 32
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})
	started := time.Now()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			projectID := projects[idx%len(projects)]
			err := s.OrgTx(ctx, orgID, func(tx *store.Tx) error {
				_, err := w.RecordTx(ctx, tx, RecordParams{
					OrgID: orgID, ProjectID: projectID, ActorPrincipalID: "prn_1", ActorKind: "human",
					Action: fmt.Sprintf("concurrent.%d", idx), ResourceType: "task", ResourceID: fmt.Sprintf("tsk_%d", idx),
					Outcome: "success", RequestID: fmt.Sprintf("req_%d", idx),
					Metadata: map[string]any{"worker": idx},
					Outbox:   &OutboxInput{EventType: "task.concurrent", EntityType: "task", EntityID: fmt.Sprintf("tsk_%d", idx), Payload: map[string]any{"worker": idx}},
				})
				return err
			})
			if err != nil {
				errCh <- fmt.Errorf("worker %d: %w", idx, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	t.Logf("32 concurrent OrgTx writes completed in %s", time.Since(started))
	outboxRows := requireRows(t, s, `SELECT sequence FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`, map[string]any{"org": orgID})
	if len(outboxRows) != workers {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), workers)
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox seq[%d] = %v, want %d", i, row["sequence"], i+1)
		}
	}
	for _, projectID := range projects {
		if err := VerifyChain(ctx, s, "project:"+projectID); err != nil {
			t.Fatalf("VerifyChain project %s: %v", projectID, err)
		}
	}
}

func openTestStoreWithDB(t *testing.T, dbName string, poolSize int) *store.Store {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := store.Open(ctx, store.Config{
		URL:       rawURL,
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  dbName,
		PoolSize:  poolSize,
	})
	if err != nil {
		t.Fatalf("Open test store %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	return s
}

// TestConcurrentTwoStoresOrgTxWritesContiguousOutbox exercises two fully
// independent Store instances (separate connection pools) writing to the same
// organization from many goroutines. It models cross-replica/cross-process
// contention: both stores compete for the organization's outbox and audit
// sequence heads. A bounded service-like retry loop is used so conflicts are
// surfaced rather than hidden; the distributed organization lease should make
// the retry path unnecessary (zero conflict retries).
func TestConcurrentTwoStoresOrgTxWritesContiguousOutbox(t *testing.T) {
	dbName := uniqueDBName(t.Name())
	stores := []*store.Store{
		openTestStoreWithDB(t, dbName, 8),
		openTestStoreWithDB(t, dbName, 8),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := stores[0].ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}

	orgID := mustID(t, id.PrefixOrganization)
	projects := []string{
		mustID(t, id.PrefixProject), mustID(t, id.PrefixProject),
		mustID(t, id.PrefixProject), mustID(t, id.PrefixProject),
	}
	w := NewWriter()
	const workersPerStore = 16
	const batchSize = 2
	const maxAttempts = 8
	totalWorkers := len(stores) * workersPerStore
	totalEvents := totalWorkers * batchSize

	var conflictRetries atomic.Int64
	var active atomic.Int64
	var maxActive atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, totalWorkers)
	start := make(chan struct{})
	started := time.Now()
	for storeIdx, st := range stores {
		for i := 0; i < workersPerStore; i++ {
			wg.Add(1)
			go func(storeIdx, idx int, st *store.Store) {
				defer wg.Done()
				<-start
				workerID := storeIdx*workersPerStore + idx
				projectID := projects[workerID%len(projects)]
				var lastErr error
				for attempt := 1; attempt <= maxAttempts; attempt++ {
					lastErr = st.OrgTx(ctx, orgID, func(tx *store.Tx) error {
						cur := active.Add(1)
						for {
							prev := maxActive.Load()
							if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
								break
							}
						}
						defer active.Add(-1)
						params := make([]RecordParams, 0, batchSize)
						for j := 0; j < batchSize; j++ {
							params = append(params, RecordParams{
								OrgID: orgID, ProjectID: projectID, ActorPrincipalID: "prn_1", ActorKind: "human",
								Action: fmt.Sprintf("concurrent.%d.%d", workerID, j), ResourceType: "task",
								ResourceID: fmt.Sprintf("tsk_%d_%d", workerID, j), Outcome: "success",
								RequestID: fmt.Sprintf("req_%d_%d", workerID, j),
								Metadata:  map[string]any{"worker": workerID, "batch": j},
								Outbox: &OutboxInput{
									EventType: "task.concurrent", EntityType: "task",
									EntityID: fmt.Sprintf("tsk_%d_%d", workerID, j),
									Payload:  map[string]any{"worker": workerID, "batch": j},
								},
							})
						}
						results, err := w.RecordManyTx(ctx, tx, params)
						if err != nil {
							return err
						}
						if len(results) != batchSize {
							return fmt.Errorf("results = %d, want %d", len(results), batchSize)
						}
						if results[1].OutboxSequence != results[0].OutboxSequence+1 {
							return fmt.Errorf("batch outbox sequences not contiguous: %d, %d", results[0].OutboxSequence, results[1].OutboxSequence)
						}
						return nil
					})
					if lastErr == nil {
						return
					}
					if !store.IsConflict(lastErr) {
						errCh <- fmt.Errorf("store %d worker %d non-conflict error: %w", storeIdx, workerID, lastErr)
						return
					}
					conflictRetries.Add(1)
					delay := time.Duration(5+attempt*2) * time.Millisecond
					select {
					case <-ctx.Done():
						errCh <- fmt.Errorf("store %d worker %d retry wait: %w (last: %v)", storeIdx, workerID, ctx.Err(), lastErr)
						return
					case <-time.After(delay):
					}
				}
				errCh <- fmt.Errorf("store %d worker %d exhausted %d attempts: %w", storeIdx, workerID, maxAttempts, lastErr)
			}(storeIdx, i, st)
		}
	}
	close(start)
	wg.Wait()
	close(errCh)
	elapsed := time.Since(started)
	for err := range errCh {
		t.Fatal(err)
	}
	t.Logf("two stores x %d goroutines wrote %d events in %s (%.1f events/s, conflict retries=%d, max simultaneous org transactions=%d)",
		totalWorkers, totalEvents, elapsed, float64(totalEvents)/elapsed.Seconds(), conflictRetries.Load(), maxActive.Load())
	if retries := conflictRetries.Load(); retries != 0 {
		t.Fatalf("conflict retries = %d, want 0 with distributed organization lease", retries)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max simultaneous org transactions = %d, want 1 (distributed lease must serialize writers)", got)
	}

	outboxRows := requireRows(t, stores[0],
		`SELECT sequence FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgID})
	if len(outboxRows) != totalEvents {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), totalEvents)
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox seq[%d] = %v, want %d", i, row["sequence"], i+1)
		}
	}
	for _, projectID := range projects {
		if err := VerifyChain(ctx, stores[1], "project:"+projectID); err != nil {
			t.Fatalf("VerifyChain project %s: %v", projectID, err)
		}
		auditRows := requireRows(t, stores[1],
			`SELECT chain_seq FROM audit_event WHERE chain_id = $c ORDER BY chain_seq ASC;`,
			map[string]any{"c": "project:" + projectID})
		for i, row := range auditRows {
			if seq, _ := intValue(row["chain_seq"]); seq != i+1 {
				t.Fatalf("project %s audit seq[%d] = %v, want %d", projectID, i, row["chain_seq"], i+1)
			}
		}
	}
}
