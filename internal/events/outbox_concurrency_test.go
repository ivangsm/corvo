package events

import (
	"context"
	"fmt"
	"sync"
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
