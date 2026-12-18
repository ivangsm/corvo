package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/id"
)

func TestOrgTxRollbackReleasesLeaseAndRollsBackDomain(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID := mustID(t, id.PrefixOrganization)
	rollbackErr := errors.New("intentional rollback")

	err := s.OrgTx(ctx, orgID, func(tx *Tx) error {
		if err := tx.Exec(ctx, `CREATE organization SET id = $id, name = 'Rolled Back';`, map[string]any{"id": orgID}); err != nil {
			return err
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("OrgTx error = %v, want rollback error", err)
	}
	if rows := requireRows(t, s, `SELECT * FROM organization;`, nil); len(rows) != 0 {
		t.Fatalf("organization rows after rollback = %d, want 0", len(rows))
	}
	if rows := requireRows(t, s, `SELECT * FROM org_tx_lock;`, nil); len(rows) != 0 {
		t.Fatalf("lease rows after rollback = %d, want 0", len(rows))
	}

	// The next operation must proceed immediately; no lock or lease remains.
	start := time.Now()
	if err := s.OrgTx(ctx, orgID, func(tx *Tx) error {
		return tx.Exec(ctx, `CREATE organization SET id = $id, name = 'Committed';`, map[string]any{"id": orgID})
	}); err != nil {
		t.Fatalf("OrgTx after rollback: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("OrgTx after rollback took %s, want prompt lease acquisition", elapsed)
	}
	if rows := requireRows(t, s, `SELECT * FROM org_tx_lock;`, nil); len(rows) != 0 {
		t.Fatalf("lease rows after commit = %d, want 0", len(rows))
	}
}

func TestOrgTxCancellationReleasesLeaseAndNextOperationProceeds(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID := mustID(t, id.PrefixOrganization)
	cancelCtx, cancel := context.WithCancel(ctx)
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.OrgTx(cancelCtx, orgID, func(tx *Tx) error {
			close(started)
			<-cancelCtx.Done()
			return cancelCtx.Err()
		})
	}()
	<-started

	rows := requireRows(t, s, `SELECT owner FROM org_tx_lock;`, nil)
	if len(rows) != 1 {
		t.Fatalf("lease rows while tx active = %d, want 1", len(rows))
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("OrgTx canceled error = %v, want context.Canceled", err)
	}
	if rows := requireRows(t, s, `SELECT * FROM org_tx_lock;`, nil); len(rows) != 0 {
		t.Fatalf("lease rows after cancellation = %d, want 0", len(rows))
	}
	start := time.Now()
	if err := s.OrgTx(ctx, orgID, func(tx *Tx) error {
		return tx.Exec(ctx, `RETURN true;`, nil)
	}); err != nil {
		t.Fatalf("OrgTx after cancellation: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("OrgTx after cancellation took %s, want prompt lease acquisition", elapsed)
	}
}

func TestOrgTxRecoversAbandonedAndExpiredLease(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID := mustID(t, id.PrefixOrganization)
	key := leaseRecordKey(orgID)
	keyVars := map[string]any{"key": key}

	// Simulate a replica that acquired the lease and crashed without releasing.
	requireExec(t, s,
		`UPSERT type::record("org_tx_lock", $key) SET owner = 'dead_replica', expires_at = time::now() + 250ms RETURN AFTER;`,
		keyVars)
	shortCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	err := s.OrgTx(shortCtx, orgID, func(tx *Tx) error {
		return tx.Exec(ctx, `RETURN true;`, nil)
	})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OrgTx under live unexpired lease error = %v, want context.DeadlineExceeded", err)
	}
	rows := requireRows(t, s, `SELECT owner FROM org_tx_lock;`, nil)
	if len(rows) != 1 || stringValue(rows[0]["owner"]) != "dead_replica" {
		t.Fatalf("live lease rows = %#v, want owner dead_replica preserved", rows)
	}

	// Wait for the lease to expire; the next OrgTx must reclaim it and release.
	start := time.Now()
	if err := s.OrgTx(ctx, orgID, func(tx *Tx) error {
		return tx.Exec(ctx, `RETURN true;`, nil)
	}); err != nil {
		t.Fatalf("OrgTx after lease expiry: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("OrgTx lease recovery took %s, want prompt recovery after TTL", elapsed)
	}
	if rows := requireRows(t, s, `SELECT * FROM org_tx_lock;`, nil); len(rows) != 0 {
		t.Fatalf("lease rows after recovery = %d, want 0", len(rows))
	}

	// A lease already expired at acquisition time is reclaimed immediately.
	requireExec(t, s,
		`UPSERT type::record("org_tx_lock", $key) SET owner = 'crashed_elsewhere', expires_at = time::now() - 1s RETURN AFTER;`,
		keyVars)
	start = time.Now()
	if err := s.OrgTx(ctx, orgID, func(tx *Tx) error {
		return tx.Exec(ctx, `RETURN true;`, nil)
	}); err != nil {
		t.Fatalf("OrgTx reclaiming already-expired lease: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("OrgTx reclaiming already-expired lease took %s", elapsed)
	}
	if rows := requireRows(t, s, `SELECT * FROM org_tx_lock;`, nil); len(rows) != 0 {
		t.Fatalf("lease rows after expired reclaim = %d, want 0", len(rows))
	}
}
