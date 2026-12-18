package store

import (
	"testing"
)

func TestReleaseDiscardsClosedConnection(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)

	db, err := s.acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := closeDB(db); err != nil {
		t.Fatalf("closeDB: %v", err)
	}
	s.release(db)

	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping after releasing closed connection: %v", err)
	}
}
