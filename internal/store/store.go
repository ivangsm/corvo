// Package store provides SurrealDB persistence primitives and schema migrations for Corvo.
package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	txCleanupTimeout   = 2 * time.Second
	closeTimeout       = 2 * time.Second
	replaceDialTimeout = 2 * time.Second
)

var (
	// ErrClosed is returned when an operation targets a closed Store.
	ErrClosed = errors.New("store: closed")
	// ErrTxClosed is returned when a Tx is used after commit or rollback.
	ErrTxClosed = errors.New("store: transaction already completed")
)

// Config holds the connection settings for a Store.
type Config struct {
	URL       string
	Username  string
	Password  string
	Namespace string
	Database  string
	PoolSize  int
}

// Store is a fixed-size pool of authenticated SurrealDB WebSocket connections.
type Store struct {
	cfg Config

	pool chan *surrealdb.DB

	stateMu   sync.Mutex
	closed    atomic.Bool
	closedCh  chan struct{}
	closeOnce sync.Once
	closeErr  error

	migrateMu sync.Mutex

	orgLockMu sync.Mutex
	orgLocks  map[string]*orgLockEntry
}

// Open validates cfg, opens and authenticates PoolSize WebSocket connections,
// verifies each one with RETURN true, and returns the ready pool. Partially
// opened connections are closed if any step fails.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, errors.New("store: context must not be nil")
	}

	s := &Store{
		cfg:      cfg,
		pool:     make(chan *surrealdb.DB, cfg.PoolSize),
		closedCh: make(chan struct{}),
	}
	opened := make([]*surrealdb.DB, 0, cfg.PoolSize)
	cleanup := func() {
		for _, db := range opened {
			closeDB(db)
		}
	}

	for i := 0; i < cfg.PoolSize; i++ {
		db, err := dial(ctx, cfg)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("store: open connection %d/%d: %w", i+1, cfg.PoolSize, err)
		}
		opened = append(opened, db)
	}
	for _, db := range opened {
		s.pool <- db
	}
	return s, nil
}

func validateConfig(cfg Config) error {
	if strings.TrimSpace(cfg.URL) == "" {
		return errors.New("store: URL is required")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return errors.New("store: URL must be a valid ws:// or wss:// URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "ws" && scheme != "wss") || u.Host == "" {
		return errors.New("store: URL must be a valid ws:// or wss:// URL with a host")
	}
	if strings.TrimSpace(cfg.Username) == "" {
		return errors.New("store: username is required")
	}
	if strings.TrimSpace(cfg.Password) == "" {
		return errors.New("store: password is required")
	}
	if strings.TrimSpace(cfg.Namespace) == "" {
		return errors.New("store: namespace is required")
	}
	if strings.TrimSpace(cfg.Database) == "" {
		return errors.New("store: database is required")
	}
	if cfg.PoolSize <= 0 {
		return errors.New("store: pool size must be greater than zero")
	}
	return nil
}

func dial(ctx context.Context, cfg Config) (*surrealdb.DB, error) {
	db, err := surrealdb.FromEndpointURLString(ctx, cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			closeDB(db)
		}
	}()

	if _, err := db.SignIn(ctx, surrealdb.Auth{Username: cfg.Username, Password: cfg.Password}); err != nil {
		return nil, fmt.Errorf("sign in: %w", err)
	}
	if err := db.Use(ctx, cfg.Namespace, cfg.Database); err != nil {
		return nil, fmt.Errorf("use namespace/database: %w", err)
	}
	if err := verifyTrue(ctx, db); err != nil {
		return nil, fmt.Errorf("health check: %w", err)
	}
	ok = true
	return db, nil
}

func verifyTrue(ctx context.Context, db *surrealdb.DB) error {
	res, err := surrealdb.Query[any](ctx, db, "RETURN true;", nil)
	if err != nil {
		return err
	}
	return checkTrueResult(res)
}

func checkTrueResult(res *[]surrealdb.QueryResult[any]) error {
	if res == nil || len(*res) == 0 {
		return errors.New("health check returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return last.Error
	}
	value, ok := last.Result.(bool)
	if !ok || !value {
		return fmt.Errorf("health check returned %T(%v), want true", last.Result, last.Result)
	}
	return nil
}

func closeDB(db *surrealdb.DB) error {
	if db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	return db.Close(ctx)
}

// Close closes all pooled connections. It is idempotent and safe to call more
// than once; subsequent calls return the result of the first close.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.stateMu.Lock()
		s.closed.Store(true)
		if s.closedCh != nil {
			close(s.closedCh)
		}
		var errs []error
		for {
			select {
			case db := <-s.pool:
				if err := closeDB(db); err != nil {
					errs = append(errs, err)
				}
			default:
				s.closeErr = errors.Join(errs...)
				s.stateMu.Unlock()
				return
			}
		}
	})
	return s.closeErr
}

// Ping checks out a pooled connection and verifies it can execute RETURN true.
func (s *Store) Ping(ctx context.Context) error {
	db, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer s.release(db)
	if err := verifyTrue(ctx, db); err != nil {
		return fmt.Errorf("store: ping: %w", err)
	}
	return nil
}

func (s *Store) acquire(ctx context.Context) (*surrealdb.DB, error) {
	if s == nil {
		return nil, ErrClosed
	}
	if ctx == nil {
		return nil, errors.New("store: context must not be nil")
	}
	if s.closed.Load() {
		return nil, ErrClosed
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closedCh:
		return nil, ErrClosed
	default:
	}
	select {
	case db := <-s.pool:
		if s.closed.Load() {
			_ = closeDB(db)
			return nil, ErrClosed
		}
		return db, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closedCh:
		return nil, ErrClosed
	}
}

func (s *Store) release(db *surrealdb.DB) {
	if db == nil {
		return
	}
	s.stateMu.Lock()
	if s.closed.Load() {
		s.stateMu.Unlock()
		_ = closeDB(db)
		return
	}
	if db.Status() == surrealdb.StatusClosed {
		s.stateMu.Unlock()
		_ = closeDB(db)
		s.replaceConnection()
		return
	}
	select {
	case s.pool <- db:
		s.stateMu.Unlock()
	default:
		s.stateMu.Unlock()
		// The pool can only be full if a connection was released twice; close
		// rather than leak it.
		_ = closeDB(db)
	}
}

func (s *Store) replaceConnection() {
	ctx, cancel := context.WithTimeout(context.Background(), replaceDialTimeout)
	defer cancel()
	replacement, err := dial(ctx, s.cfg)
	if err != nil {
		return
	}
	s.stateMu.Lock()
	if s.closed.Load() {
		s.stateMu.Unlock()
		_ = closeDB(replacement)
		return
	}
	select {
	case s.pool <- replacement:
		s.stateMu.Unlock()
	default:
		s.stateMu.Unlock()
		_ = closeDB(replacement)
	}
}

// Query executes query on a pooled connection and returns all statement results.
func (s *Store) Query(ctx context.Context, query string, vars map[string]any) (*[]surrealdb.QueryResult[any], error) {
	db, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer s.release(db)
	return surrealdb.Query[any](ctx, db, query, vars)
}

// Exec executes query on a pooled connection and discards its results.
func (s *Store) Exec(ctx context.Context, query string, vars map[string]any) error {
	_, err := s.Query(ctx, query, vars)
	return err
}

// Tx checks out one connection, starts an interactive transaction, and invokes
// fn with a Tx bound to it. If fn returns an error the transaction is cancelled
// and fn's error is returned. If fn succeeds the transaction is committed; a
// commit failure cancels the transaction and returns the commit error.
func (s *Store) Tx(ctx context.Context, fn func(tx *Tx) error) error {
	if fn == nil {
		return errors.New("store: transaction callback must not be nil")
	}
	db, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer s.release(db)

	raw, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin transaction: %w", err)
	}
	tx := &Tx{raw: raw}

	completed := false
	defer func() {
		if !completed {
			tx.rollback()
		}
	}()

	if err := fn(tx); err != nil {
		tx.rollback()
		completed = true
		return err
	}
	if err := tx.commit(ctx); err != nil {
		completed = true
		return fmt.Errorf("store: commit transaction: %w", err)
	}
	completed = true
	return nil
}

// Tx is an interactive transaction bound to a single checked-out connection.
// Its state and operations are serialized; it must not be used once Store.Tx
// has finished running its callback.
type Tx struct {
	raw  *surrealdb.Transaction
	mu   sync.Mutex
	done bool
}

// Query executes query inside the transaction.
func (tx *Tx) Query(ctx context.Context, query string, vars map[string]any) (*[]surrealdb.QueryResult[any], error) {
	if tx == nil {
		return nil, ErrTxClosed
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if tx.done {
		return nil, ErrTxClosed
	}
	res, err := surrealdb.Query[any](ctx, tx.raw, query, vars)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Exec executes query inside the transaction and discards its results.
func (tx *Tx) Exec(ctx context.Context, query string, vars map[string]any) error {
	_, err := tx.Query(ctx, query, vars)
	return err
}

func (tx *Tx) commit(ctx context.Context) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if tx.done {
		return ErrTxClosed
	}
	err := tx.raw.Commit(ctx)
	tx.done = true
	if err != nil {
		tx.cancelLocked()
	}
	return err
}

func (tx *Tx) rollback() {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if tx.done {
		return
	}
	tx.done = true
	tx.cancelLocked()
}

func (tx *Tx) cancelLocked() {
	ctx, cancel := context.WithTimeout(context.Background(), txCleanupTimeout)
	defer cancel()
	_ = tx.raw.Cancel(ctx)
}

// IsConflict reports whether err represents a retryable transaction or unique
// index write conflict surfaced by SurrealDB.
func IsConflict(err error) bool {
	if err == nil {
		return false
	}
	var serverErr surrealdb.ServerError
	if errors.As(err, &serverErr) {
		// Avoid passing a ServerError value to the SDK helper, whose pointer
		// As method is unsafe on values; mirror its Query/TransactionConflict
		// detail check directly.
		if serverErr.Kind == surrealdb.KindQuery {
			if details, ok := serverErr.Details.(map[string]any); ok {
				if kind, _ := details["kind"].(string); kind == "TransactionConflict" {
					return true
				}
			}
		}
	} else if surrealdb.IsTransactionConflict(err) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"transaction conflict",
		"write conflict",
		"failed transaction",
		"cancelled transaction",
		"already contains",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
