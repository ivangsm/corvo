package store

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

const (
	// orgLeaseTTL bounds how long an abandoned cross-process organization lease
	// remains held after a crash or lost release. The TTL is evaluated with
	// SurrealDB server time, so replicas do not rely on synchronized clocks.
	orgLeaseTTL = 15 * time.Second
	// orgLeaseReleaseTimeout bounds best-effort lease release after a
	// transaction finishes, independently of the caller's canceled context.
	orgLeaseReleaseTimeout  = 2 * time.Second
	orgLeaseReleaseAttempts = 5

	// acquireOrgLeaseSQL updates an expired or self-owned lease, or inserts a
	// fresh lease when none exists, in one atomic statement. An empty RETURN
	// AFTER result means another live owner holds the lease.
	acquireOrgLeaseSQL = `
UPSERT type::record("org_tx_lock", $key)
SET owner = $owner, expires_at = time::now() + 15s
WHERE expires_at < time::now() OR owner = $owner
RETURN AFTER;`

	// releaseOrgLeaseSQL deletes only the caller's own lease. If the lease
	// expired and was reclaimed by another owner, this is a no-op.
	releaseOrgLeaseSQL = `
DELETE type::record("org_tx_lock", $key) WHERE owner = $owner;`
)

// orgLockEntry is a context-aware one-slot semaphore used to serialize
// in-process transactions that write to the same organization's audit/outbox
// chains. Serializing before the network lease begins avoids local thundering
// herds and is cheap for single-process deployments.
type orgLockEntry struct {
	ch   chan struct{}
	refs int
}

func (s *Store) acquireOrgLock(ctx context.Context, orgID string) (func(), error) {
	if orgID == "" {
		return func() {}, nil
	}
	s.orgLockMu.Lock()
	if s.orgLocks == nil {
		s.orgLocks = make(map[string]*orgLockEntry)
	}
	entry, ok := s.orgLocks[orgID]
	if !ok {
		entry = &orgLockEntry{ch: make(chan struct{}, 1)}
		s.orgLocks[orgID] = entry
	}
	entry.refs++
	s.orgLockMu.Unlock()

	dropRef := func() {
		s.orgLockMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.orgLocks, orgID)
		}
		s.orgLockMu.Unlock()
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

// OrgTx acquires the per-Store local organization lock, then the shared
// SurrealDB lease for orgID, starts a transaction, and releases both only after
// the transaction commits or rolls back. The local lock prevents in-process
// contention; the database lease serializes transactions across independent
// Store instances and corvod replicas so outbox and audit sequence heads do not
// collide. Lease acquisition waits with context-aware backoff instead of
// surfacing contention as transaction conflicts. SurrealDB OCC and unique
// indexes remain the correctness backstop if a lease expires mid-transaction.
func (s *Store) OrgTx(ctx context.Context, orgID string, fn func(tx *Tx) error) error {
	if s == nil {
		return ErrClosed
	}
	unlock, err := s.acquireOrgLock(ctx, orgID)
	if err != nil {
		return fmt.Errorf("store: acquire organization lock: %w", err)
	}
	if orgID == "" {
		defer unlock()
		return s.Tx(ctx, fn)
	}

	releaseLease, err := s.acquireOrgLease(ctx, orgID)
	if err != nil {
		unlock()
		return err
	}
	defer func() {
		releaseLease()
		unlock()
	}()
	return s.Tx(ctx, fn)
}

func leaseRecordKey(orgID string) string {
	sum := sha256.Sum256([]byte(orgID))
	return hex.EncodeToString(sum[:])
}

func newLeaseOwner() (string, error) {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func orgLeaseRetryDelay(attempt int) time.Duration {
	base := 2 * time.Millisecond
	if attempt > 1 {
		shift := attempt - 1
		if shift > 3 {
			shift = 3
		}
		base <<= shift
	}
	if base > 20*time.Millisecond {
		base = 20 * time.Millisecond
	}
	jitter := time.Duration(rand.Int64N(int64(base/2) + 1))
	return base + jitter
}

func (s *Store) acquireOrgLease(ctx context.Context, orgID string) (func(), error) {
	key := leaseRecordKey(orgID)
	owner, err := newLeaseOwner()
	if err != nil {
		return nil, fmt.Errorf("store: generate organization lease owner: %w", err)
	}
	vars := map[string]any{"key": key, "owner": owner}
	for attempt := 1; ; attempt++ {
		res, qerr := s.Query(ctx, acquireOrgLeaseSQL, vars)
		rows, queryErr := queryResultMaps(res)
		if qerr != nil {
			queryErr = qerr
		}
		if queryErr == nil {
			if len(rows) > 0 {
				if got := stringValue(rows[0]["owner"]); got != owner {
					return nil, fmt.Errorf("store: organization lease owner mismatch: got %q, want %q", got, owner)
				}
				return func() { s.releaseOrgLease(key, owner) }, nil
			}
		} else if !IsConflict(queryErr) {
			return nil, fmt.Errorf("store: acquire organization lease: %w", queryErr)
		}
		timer := time.NewTimer(orgLeaseRetryDelay(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("store: acquire organization lease: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (s *Store) releaseOrgLease(key, owner string) {
	ctx, cancel := context.WithTimeout(context.Background(), orgLeaseReleaseTimeout)
	defer cancel()
	vars := map[string]any{"key": key, "owner": owner}
	for attempt := 1; attempt <= orgLeaseReleaseAttempts; attempt++ {
		res, qerr := s.Query(ctx, releaseOrgLeaseSQL, vars)
		_, err := queryResultMaps(res)
		if qerr != nil {
			err = qerr
		}
		if err == nil {
			return
		}
		if !IsConflict(err) {
			return
		}
		timer := time.NewTimer(orgLeaseRetryDelay(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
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
