package events

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

func TestVerifyChainV2RejectsPreviousHashRewrite(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	prjID := mustID(t, id.PrefixProject)
	chainID := "project:" + prjID
	w := NewWriter()
	p := sampleParams(orgID)
	p.ProjectID = prjID
	p.Metadata = map[string]any{"k": "v"}
	for i := 0; i < 3; i++ {
		if err := s.Tx(ctx, func(tx *store.Tx) error {
			_, err := w.RecordTx(ctx, tx, p)
			return err
		}); err != nil {
			t.Fatalf("RecordTx %d: %v", i+1, err)
		}
	}
	rows := requireRows(t, s, `SELECT hash_version, previous_hash, hash FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq ASC;`,
		map[string]any{"chain_id": chainID})
	if len(rows) != 3 {
		t.Fatalf("audit rows = %d, want 3", len(rows))
	}
	const wantHashVersion = "corvo.audit.v2"
	if auditHashVersionV2 != wantHashVersion {
		t.Fatalf("auditHashVersionV2 = %q, want %q", auditHashVersionV2, wantHashVersion)
	}
	for i, row := range rows {
		if row["hash_version"] != wantHashVersion {
			t.Fatalf("row %d hash_version = %#v, want %s", i+1, row["hash_version"], wantHashVersion)
		}
	}
	if rows[0]["previous_hash"] != genesisHash {
		t.Fatalf("first previous_hash = %v, want genesis", rows[0]["previous_hash"])
	}
	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain before tamper: %v", err)
	}

	// Simulate the v1-chain attack: rewrite event 1, recompute its hash, then
	// rewrite event 2's previous_hash link without touching hash 2. Under v1
	// this passed because previous_hash was not in the hashed preimage; under v2
	// event 2's recomputed hash must differ from its stored hash.
	metadataJSON, err := canonicalMetadataJSON(p.Metadata)
	if err != nil {
		t.Fatalf("canonicalMetadataJSON: %v", err)
	}
	tampered := p
	tampered.Action = "tampered.action"
	tamperedHash, err := computeAuditHashV2(chainID, 1, genesisHash, tampered, metadataJSON)
	if err != nil {
		t.Fatalf("computeAuditHashV2 tampered: %v", err)
	}
	if err := s.Exec(ctx,
		`UPDATE audit_event SET action = $action, hash = $hash WHERE chain_id = $chain_id AND chain_seq = 1;`,
		map[string]any{"action": tampered.Action, "hash": tamperedHash, "chain_id": chainID}); err != nil {
		t.Fatalf("tamper event 1: %v", err)
	}
	if err := s.Exec(ctx,
		`UPDATE audit_event SET previous_hash = $hash WHERE chain_id = $chain_id AND chain_seq = 2;`,
		map[string]any{"hash": tamperedHash, "chain_id": chainID}); err != nil {
		t.Fatalf("relink event 2: %v", err)
	}
	err = VerifyChain(ctx, s, chainID)
	if err == nil {
		t.Fatalf("VerifyChain accepted v2 previous_hash rewrite attack")
	}
	if !errors.Is(err, ErrChainIntegrity) {
		t.Fatalf("VerifyChain error = %v, want ErrChainIntegrity", err)
	}
	if !strings.Contains(err.Error(), "seq 2") || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("VerifyChain error = %q, want seq 2 hash mismatch", err.Error())
	}
}

func TestVerifyChainSupportsLegacyV1AndMixedChain(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	prjID := mustID(t, id.PrefixProject)
	chainID := "project:" + prjID
	p := sampleParams(orgID)
	p.ProjectID = prjID
	p.TraceID = ""
	p.Metadata = map[string]any{"legacy": "v1"}
	metadataJSON, err := canonicalMetadataJSON(p.Metadata)
	if err != nil {
		t.Fatalf("canonicalMetadataJSON: %v", err)
	}
	legacyHash, err := computeAuditHashV1(chainID, 1, p, metadataJSON)
	if err != nil {
		t.Fatalf("computeAuditHashV1: %v", err)
	}
	auditID := mustID(t, id.PrefixAuditEvent)
	if err := s.Exec(ctx,
		`CREATE audit_event SET
			id = $id, org_id = $org_id, workspace_id = NONE, project_id = $project_id,
			chain_id = $chain_id, chain_seq = 1, actor_principal_id = $actor_id,
			actor_kind = $actor_kind, action = $action, resource_type = $resource_type,
			resource_id = $resource_id, outcome = $outcome, request_id = $request_id,
			trace_id = NONE, before_hash = NONE, after_hash = NONE, metadata_json = $metadata_json,
			previous_hash = $previous_hash, hash = $hash, hash_version = NONE;`,
		map[string]any{
			"id":            auditID,
			"org_id":        p.OrgID,
			"project_id":    p.ProjectID,
			"chain_id":      chainID,
			"actor_id":      p.ActorPrincipalID,
			"actor_kind":    p.ActorKind,
			"action":        p.Action,
			"resource_type": p.ResourceType,
			"resource_id":   p.ResourceID,
			"outcome":       p.Outcome,
			"request_id":    p.RequestID,
			"metadata_json": string(metadataJSON),
			"previous_hash": genesisHash,
			"hash":          legacyHash,
		}); err != nil {
		t.Fatalf("insert legacy v1 audit row: %v", err)
	}
	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain legacy v1: %v", err)
	}

	// A new v2 event can extend an existing v1 chain: the chain link still
	// verifies and each row is checked with its own recorded hash version.
	w := NewWriter()
	var v2Result RecordResult
	if err := s.Tx(ctx, func(tx *store.Tx) error {
		var err error
		v2Result, err = w.RecordTx(ctx, tx, p)
		return err
	}); err != nil {
		t.Fatalf("RecordTx v2 after v1: %v", err)
	}
	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain mixed v1/v2: %v", err)
	}
	rows := requireRows(t, s,
		`SELECT chain_seq, hash_version, previous_hash, hash FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq ASC;`,
		map[string]any{"chain_id": chainID})
	if len(rows) != 2 || rows[1]["hash_version"] != auditHashVersionV2 || rows[1]["previous_hash"] != legacyHash ||
		rows[1]["hash"] != v2Result.AuditHash {
		t.Fatalf("mixed chain rows mismatch: %#v", rows)
	}

	// Corrupting a legacy v1 event still fails verification.
	if err := s.Exec(ctx, `UPDATE audit_event SET action = 'tampered' WHERE chain_id = $chain_id AND chain_seq = 1;`,
		map[string]any{"chain_id": chainID}); err != nil {
		t.Fatalf("tamper legacy row: %v", err)
	}
	err = VerifyChain(context.Background(), s, chainID)
	if err == nil || !errors.Is(err, ErrChainIntegrity) {
		t.Fatalf("VerifyChain corrupted v1 error = %v, want ErrChainIntegrity", err)
	}
}
