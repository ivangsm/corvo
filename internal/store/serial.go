package store

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// orgLockEntry is a context-aware one-slot semaphore used to serialize
// in-process transactions that write to the same organization's audit/outbox
// chains. Serializing before the transaction begins avoids SurrealDB OCC
// conflicts on the per-chain and per-org sequence heads.
type orgLockEntry struct {
	ch   chan struct{}
	refs int
}

var orgLocks = struct {
	sync.Mutex
	entries map[string]*orgLockEntry
}{entries: make(map[string]*orgLockEntry)}

func acquireOrgLock(ctx context.Context, orgID string) (func(), error) {
	if orgID == "" {
		return func() {}, nil
	}
	orgLocks.Lock()
	entry, ok := orgLocks.entries[orgID]
	if !ok {
		entry = &orgLockEntry{ch: make(chan struct{}, 1)}
		orgLocks.entries[orgID] = entry
	}
	entry.refs++
	orgLocks.Unlock()

	dropRef := func() {
		orgLocks.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(orgLocks.entries, orgID)
		}
		orgLocks.Unlock()
	}

	select {
	case entry.ch <- struct{}{}:
		return func() {
			<-entry.ch
			dropRef()
		}, nil
	case <-ctx.Done():
		dropRef()
		return nil, ctx.Err()
	}
}

// OrgTx acquires the shared in-process organization transaction lock, starts
// a transaction, and releases the lock only after the transaction commits or
// rolls back. It preserves Tx semantics while preventing concurrent writers
// in the same process from colliding on organization outbox/audit sequences.
func (s *Store) OrgTx(ctx context.Context, orgID string, fn func(tx *Tx) error) error {
	unlock, err := acquireOrgLock(ctx, orgID)
	if err != nil {
		return fmt.Errorf("store: acquire organization lock: %w", err)
	}
	defer unlock()
	return s.Tx(ctx, fn)
}

// NormalizeRow converts SurrealDB SDK record/time values from a RETURN AFTER
// result into the string representation used by the normal projection-backed
// decoders.
func NormalizeRow(row map[string]any) map[string]any {
	for k, v := range row {
		switch x := v.(type) {
		case models.RecordID:
			row[k] = fmt.Sprint(x.ID)
		case time.Time:
			row[k] = x.UTC().Format("2006-01-02T15:04:05.000000000Z")
		case models.CustomDateTime:
			row[k] = x.Time.UTC().Format("2006-01-02T15:04:05.000000000Z")
		case *models.CustomDateTime:
			if x != nil {
				row[k] = x.Time.UTC().Format("2006-01-02T15:04:05.000000000Z")
			}
		}
	}
	return row
}

// NormalizeRows applies NormalizeRow to each row in place.
func NormalizeRows(rows []map[string]any) []map[string]any {
	for _, row := range rows {
		NormalizeRow(row)
	}
	return rows
}
