package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/id"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

func TestOpenValidation(t *testing.T) {
	base := Config{
		URL:       "ws://127.0.0.1:18000",
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  "test",
		PoolSize:  1,
	}
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"pool zero", func(c *Config) { c.PoolSize = 0 }},
		{"pool negative", func(c *Config) { c.PoolSize = -2 }},
		{"missing url", func(c *Config) { c.URL = "" }},
		{"http url", func(c *Config) { c.URL = "http://127.0.0.1:18000" }},
		{"url no host", func(c *Config) { c.URL = "ws://" }},
		{"missing username", func(c *Config) { c.Username = "" }},
		{"blank username", func(c *Config) { c.Username = "  " }},
		{"missing password", func(c *Config) { c.Password = "" }},
		{"blank password", func(c *Config) { c.Password = " " }},
		{"missing namespace", func(c *Config) { c.Namespace = "" }},
		{"missing database", func(c *Config) { c.Database = "" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if _, err := Open(context.Background(), cfg); err == nil {
				t.Fatalf("Open(%#v): expected validation error, got nil", cfg)
			}
		})
	}
}

func TestOpenUnreachableServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := Open(ctx, Config{
		URL:       "ws://127.0.0.1:1",
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  "unreachable",
		PoolSize:  2,
	})
	if err == nil {
		t.Fatalf("Open against unreachable server: expected error, got nil")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("Open unreachable took too long: %s", time.Since(start))
	}
}

func TestPingAndClose(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := s.Ping(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ping after Close error = %v, want ErrClosed", err)
	}
	if _, err := s.Query(ctx, "RETURN true;", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("Query after Close error = %v, want ErrClosed", err)
	}
}

func TestPoolConcurrentQueries(t *testing.T) {
	s := newTestStore(t, 4)
	const workers = 24
	const perWorker = 8

	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)
	start := make(chan struct{})

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for i := 0; i < perWorker; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				value := fmt.Sprintf("worker-%d-iter-%d", worker, i)
				res, err := s.Query(ctx, "RETURN $value;", map[string]any{"value": value})
				cancel()
				if err != nil {
					errCh <- fmt.Errorf("worker %d iter %d query: %w", worker, i, err)
					return
				}
				if res == nil || len(*res) == 0 {
					errCh <- fmt.Errorf("worker %d iter %d empty result", worker, i)
					return
				}
				got, ok := (*res)[len(*res)-1].Result.(string)
				if !ok || got != value {
					errCh <- fmt.Errorf("worker %d iter %d result=%#v want %q", worker, i, (*res)[len(*res)-1].Result, value)
					return
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Verify the pool is still fully usable after concurrent load.
	ctx := testContext(t)
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping after concurrent queries: %v", err)
	}
}

func TestTxCommitVisible(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID, err := id.New(id.PrefixOrganization)
	if err != nil {
		t.Fatalf("id.New: %v", err)
	}

	var captured *Tx
	err = s.Tx(ctx, func(tx *Tx) error {
		captured = tx
		if err := tx.Exec(ctx,
			`CREATE organization SET id = $id, name = $name;`,
			map[string]any{"id": orgID, "name": "Committed Org"}); err != nil {
			return fmt.Errorf("create organization: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Tx commit: %v", err)
	}

	rows := requireRows(t, s, `SELECT name FROM organization;`, nil)
	if len(rows) != 1 || rows[0]["name"] != "Committed Org" {
		t.Fatalf("committed row not visible: %#v", rows)
	}

	if _, err := captured.Query(ctx, "SELECT * FROM organization;", nil); !errors.Is(err, ErrTxClosed) {
		t.Fatalf("Tx.Query after commit error = %v, want ErrTxClosed", err)
	}
	if err := captured.Exec(ctx, "SELECT * FROM organization;", nil); !errors.Is(err, ErrTxClosed) {
		t.Fatalf("Tx.Exec after commit error = %v, want ErrTxClosed", err)
	}
}

func TestTxRollbackOnFnError(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID, err := id.New(id.PrefixOrganization)
	if err != nil {
		t.Fatalf("id.New: %v", err)
	}

	sentinel := errors.New("callback failure")
	var captured *Tx
	err = s.Tx(ctx, func(tx *Tx) error {
		captured = tx
		if err := tx.Exec(ctx,
			`CREATE organization SET id = $id, name = 'Rolled Back';`,
			map[string]any{"id": orgID}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Tx error = %v, want sentinel", err)
	}

	rows := requireRows(t, s, `SELECT name FROM organization;`, nil)
	if len(rows) != 0 {
		t.Fatalf("rolled-back row persisted: %#v", rows)
	}
	if _, err := captured.Query(ctx, "RETURN true;", nil); !errors.Is(err, ErrTxClosed) {
		t.Fatalf("Tx.Query after rollback error = %v, want ErrTxClosed", err)
	}

	// The single pooled connection must be reusable after rollback.
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping after rollback: %v", err)
	}
}

func TestTxPanicRollsBack(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	orgID, err := id.New(id.PrefixOrganization)
	if err != nil {
		t.Fatalf("id.New: %v", err)
	}

	var panicked bool
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = s.Tx(ctx, func(tx *Tx) error {
			if err := tx.Exec(ctx, `CREATE organization SET id = $id, name = 'Panic';`, map[string]any{"id": orgID}); err != nil {
				return err
			}
			panic("boom")
		})
	}()
	if !panicked {
		t.Fatalf("expected panic to propagate")
	}
	rows := requireRows(t, s, `SELECT name FROM organization;`, nil)
	if len(rows) != 0 {
		t.Fatalf("transaction from panicked callback persisted: %#v", rows)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping after panic rollback: %v", err)
	}
}

func TestTxConcurrentQueriesSerialized(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)
	const workers = 8

	err := s.Tx(ctx, func(tx *Tx) error {
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				value := fmt.Sprintf("tx-%d", n)
				res, qerr := tx.Query(ctx, "RETURN $value;", map[string]any{"value": value})
				if qerr != nil {
					errCh <- qerr
					return
				}
				if res == nil || len(*res) == 0 {
					errCh <- fmt.Errorf("empty result for %s", value)
					return
				}
				got, ok := (*res)[len(*res)-1].Result.(string)
				if !ok || got != value {
					errCh <- fmt.Errorf("result = %#v, want %q", (*res)[len(*res)-1].Result, value)
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for chErr := range errCh {
			return chErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Tx concurrent queries: %v", err)
	}
}

type wrappedTestError struct {
	err error
}

func (e wrappedTestError) Error() string { return "wrapped: " + e.err.Error() }
func (e wrappedTestError) Unwrap() error { return e.err }

func TestIsConflict(t *testing.T) {
	sdkConflict := &surrealdb.ServerError{
		Kind:    surrealdb.KindQuery,
		Details: map[string]any{"kind": "TransactionConflict"},
	}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain", errors.New("some unrelated failure"), false},
		{"plain conflict word only", errors.New("conflict"), false},
		{"sdk conflict", sdkConflict, true},
		{"sdk conflict value", *sdkConflict, true},
		{"wrapped sdk conflict", wrappedTestError{err: sdkConflict}, true},
		{"transaction conflict text", errors.New("Transaction Conflict detected"), true},
		{"write conflict text", errors.New("WRITE CONFLICT on record"), true},
		{"failed transaction text", errors.New("Failed Transaction"), true},
		{"cancelled transaction text", errors.New("The query was not executed due to a cancelled transaction"), true},
		{"already contains text", errors.New("Database index `x` already contains 'id'"), true},
		{"wrapped text", fmt.Errorf("exec: %w", errors.New("write conflict")), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsConflict(tc.err); got != tc.want {
				t.Errorf("IsConflict(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestQueryContextCancellationDuringCheckout(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)
	// Hold the only connection in a transaction while a second query waits.
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.Tx(ctx, func(tx *Tx) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	cancelCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := s.Query(cancelCtx, "RETURN true;", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Query while pool exhausted error = %v, want context.DeadlineExceeded", err)
	}
	close(release)
	if txErr := <-done; txErr != nil {
		t.Fatalf("held Tx: %v", txErr)
	}
}

func TestErrorMessagesDoNotLeakConfigSecrets(t *testing.T) {
	// Validation failures must not echo credentials.
	secret := "super-secret-password-value"
	_, err := Open(context.Background(), Config{
		URL:      "ws://127.0.0.1:18000",
		Username: "",
		Password: secret,
		PoolSize: 0,
	})
	if err == nil {
		t.Fatalf("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks password: %v", err)
	}
}
