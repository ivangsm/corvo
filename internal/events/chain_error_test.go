package events

import (
	"context"
	"errors"
	"testing"

	"github.com/ivangsm/corvo/internal/store"
)

func TestVerifyChainDistinguishesIntegrityAndOperationalErrors(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)

	const orgID = "org_chain_integrity_test"
	if err := s.Tx(ctx, func(tx *store.Tx) error {
		_, err := NewWriter().RecordTx(ctx, tx, RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: "prn_chain_test",
			ActorKind:        "human",
			Action:           "test.action",
			ResourceType:     "test",
			ResourceID:       "res_1",
			Outcome:          "success",
			RequestID:        "req_chain_test",
		})
		return err
	}); err != nil {
		t.Fatalf("RecordTx: %v", err)
	}
	chainID := "org:" + orgID
	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain before tamper: %v", err)
	}

	if err := s.Exec(ctx, `UPDATE audit_event SET action = 'tampered' WHERE chain_id = $chain_id;`,
		map[string]any{"chain_id": chainID}); err != nil {
		t.Fatalf("tamper audit event: %v", err)
	}
	err := VerifyChain(ctx, s, chainID)
	if err == nil {
		t.Fatalf("VerifyChain after tamper: expected error")
	}
	if !errors.Is(err, ErrChainIntegrity) {
		t.Fatalf("VerifyChain tamper error = %v, want ErrChainIntegrity", err)
	}
	var integrity *ChainIntegrityError
	if !errors.As(err, &integrity) || integrity.Reason == "" {
		t.Fatalf("VerifyChain tamper error type/reason = %T %+v", err, integrity)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	err = VerifyChain(canceledCtx, s, chainID)
	if err == nil {
		t.Fatalf("VerifyChain with canceled context: expected error")
	}
	if errors.Is(err, ErrChainIntegrity) {
		t.Fatalf("VerifyChain canceled context was misclassified as integrity error: %v", err)
	}

	closedStore := newTestStore(t, 1)
	if err := closedStore.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	err = VerifyChain(ctx, closedStore, chainID)
	if !errors.Is(err, store.ErrClosed) {
		t.Fatalf("VerifyChain closed store error = %v, want store.ErrClosed", err)
	}
	if errors.Is(err, ErrChainIntegrity) {
		t.Fatalf("VerifyChain closed store was misclassified as integrity error: %v", err)
	}
}
