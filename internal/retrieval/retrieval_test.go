package retrieval

import (
	"math"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestIndexMemoryAndSearchIntegration(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	emb := &fakeEmbedder{model: "fake-embed-v1"}
	svc := New(s, events.NewWriter(), emb)

	memID := mustID(t, id.PrefixMemory)
	key := "docs/webhook"
	secret := "AUDIT_SECRET_TOKEN_SHOULD_NOT_LEAK_987"
	content := "webhook retry outbox delivery idempotency key canonical reference " + secret
	res, err := svc.IndexMemory(ctx, f.Actor, metaFor("index_webhook"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, 1, "hash_rev1", content)
	if err != nil {
		t.Fatalf("IndexMemory: %v", err)
	}
	if res.MemoryID != memID || res.MemoryKey != key || res.RevisionSeq != 1 || res.RevisionHash != "hash_rev1" {
		t.Fatalf("unexpected index result metadata: %+v", res)
	}
	if len(res.Chunks) != 1 || res.Embedded != 1 || res.Failed != 0 || res.Degraded {
		t.Fatalf("unexpected index result counts: %+v", res)
	}
	chunk := res.Chunks[0]
	if chunk.ChunkIndex != 0 || chunk.Text != content || chunk.EmbeddingStatus != statusReady ||
		chunk.TokenEstimate <= 0 || chunk.CreatedAt == "" || chunk.OrgID != f.OrgID ||
		chunk.WorkspaceID != f.WorkspaceID || chunk.ProjectID != f.ProjectID ||
		chunk.MemoryID != memID || chunk.MemoryKey != key || chunk.RevisionSeq != 1 || chunk.RevisionHash != "hash_rev1" {
		t.Fatalf("unexpected chunk: %+v", chunk)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("unexpected row counts chunk=%d vector=%d", countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	vecRows := requireRows(t, s, `SELECT chunk_id, org_id, workspace_id, project_id, memory_id, memory_key,
		revision_seq, revision_hash, embedding_model, dimensions, array::len(embedding) AS emb_len
		FROM memory_chunk_vector;`, nil)
	if len(vecRows) != 1 {
		t.Fatalf("vector rows = %#v", vecRows)
	}
	vr := vecRows[0]
	if vr["chunk_id"] != chunk.ID || vr["org_id"] != f.OrgID || vr["workspace_id"] != f.WorkspaceID ||
		vr["project_id"] != f.ProjectID || vr["memory_id"] != memID || vr["memory_key"] != key ||
		vr["revision_hash"] != "hash_rev1" || vr["embedding_model"] != "fake-embed-v1" {
		t.Fatalf("unexpected vector row: %#v", vr)
	}
	if dims, ok := intValue(vr["dimensions"]); !ok || dims != VectorDimensions {
		t.Fatalf("vector dimensions = %v", vr["dimensions"])
	}
	if embLen, ok := intValue(vr["emb_len"]); !ok || embLen != VectorDimensions {
		t.Fatalf("embedding length = %v", vr["emb_len"])
	}

	// Audit and outbox rows exist, carry no full content, and chain verifies.
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	auditRows := requireRows(t, s, `SELECT action, resource_type, resource_id, after_hash, metadata_json
		FROM audit_event WHERE action = 'memory.index';`, nil)
	if len(auditRows) != 1 {
		t.Fatalf("audit rows = %#v", auditRows)
	}
	metaJSON := stringValue(auditRows[0]["metadata_json"])
	if strings.Contains(metaJSON, secret) || strings.Contains(metaJSON, content) {
		t.Fatalf("audit metadata leaked content: %s", metaJSON)
	}
	for _, needle := range []string{memID, key, `"chunk_count":1`, `"embedded_count":1`} {
		if !strings.Contains(metaJSON, needle) {
			t.Fatalf("audit metadata missing %q: %s", needle, metaJSON)
		}
	}
	if auditRows[0]["action"] != "memory.index" || auditRows[0]["resource_type"] != "memory" ||
		auditRows[0]["resource_id"] != memID || auditRows[0]["after_hash"] != "hash_rev1" {
		t.Fatalf("unexpected audit row: %#v", auditRows[0])
	}
	outboxRows := requireRows(t, s, `SELECT event_type, entity_type, entity_id, payload_json FROM outbox_event;`, nil)
	if len(outboxRows) != 1 || outboxRows[0]["event_type"] != "memory.indexed" ||
		outboxRows[0]["entity_type"] != "memory" || outboxRows[0]["entity_id"] != memID {
		t.Fatalf("outbox rows = %#v", outboxRows)
	}
	if payload := stringValue(outboxRows[0]["payload_json"]); strings.Contains(payload, secret) || strings.Contains(payload, content) {
		t.Fatalf("outbox payload leaked content: %s", payload)
	}

	// Lexical search finds the chunk with snippet, rank and score.
	lex, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "webhook, RETRY!", Mode: ModeLexical,
	})
	if err != nil {
		t.Fatalf("lexical Search: %v", err)
	}
	if lex.Mode != ModeLexical || lex.Degraded || len(lex.Hits) != 1 {
		t.Fatalf("unexpected lexical result: %+v", lex)
	}
	hit := lex.Hits[0]
	if hit.ChunkID != chunk.ID || hit.MemoryID != memID || hit.MemoryKey != key ||
		hit.RevisionSeq != 1 || hit.RevisionHash != "hash_rev1" || hit.ChunkIndex != 0 ||
		hit.LexicalRank == nil || *hit.LexicalRank != 1 || hit.VectorRank != nil ||
		hit.Score <= 0 || hit.Snippet == "" || hit.Text != content {
		t.Fatalf("unexpected lexical hit: %+v", hit)
	}

	// Empty lexical matches return a non-nil empty slice.
	none, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		Query: "nonexistenttermxyz", Mode: ModeLexical,
	})
	if err != nil {
		t.Fatalf("empty lexical Search: %v", err)
	}
	if none.Hits == nil || len(none.Hits) != 0 || none.Degraded {
		t.Fatalf("unexpected empty result: %+v", none)
	}

	// Vector search with an explicit query embedding.
	vecRes, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		Query: "webhook retry", Mode: ModeVector,
		QueryEmbedding: explicitVector(VectorDimensions, map[int]float64{0: 1, 1: 1}),
	})
	if err != nil {
		t.Fatalf("vector Search: %v", err)
	}
	if vecRes.Degraded || len(vecRes.Hits) != 1 {
		t.Fatalf("unexpected vector result: %+v", vecRes)
	}
	vh := vecRes.Hits[0]
	if vh.ChunkID != chunk.ID || vh.LexicalRank != nil || vh.VectorRank == nil || *vh.VectorRank != 1 || vh.Score <= 0 {
		t.Fatalf("unexpected vector hit: %+v", vh)
	}

	// Hybrid search fuses lexical and vector lists and dedupes the same chunk.
	hyb, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "webhook retry", Mode: ModeHybrid,
	})
	if err != nil {
		t.Fatalf("hybrid Search: %v", err)
	}
	if hyb.Mode != ModeHybrid || hyb.Degraded || len(hyb.Hits) != 1 {
		t.Fatalf("unexpected hybrid result: %+v", hyb)
	}
	hh := hyb.Hits[0]
	if hh.LexicalRank == nil || *hh.LexicalRank != 1 || hh.VectorRank == nil || *hh.VectorRank != 1 {
		t.Fatalf("hybrid ranks = %v/%v", hh.LexicalRank, hh.VectorRank)
	}
	wantScore := 0.35/(60+1) + 0.65/(60+1)
	if diff := hh.Score - wantScore; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("hybrid score = %v, want %v", hh.Score, wantScore)
	}

	// Default mode uses hybrid and default limit works with no OrgID/WorkspaceID in request.
	def, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "webhook retry"})
	if err != nil {
		t.Fatalf("default Search: %v", err)
	}
	if def.Mode != ModeHybrid || len(def.Hits) != 1 {
		t.Fatalf("unexpected default search result: %+v", def)
	}
}

func TestSearchValidationErrors(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})
	memID := mustID(t, id.PrefixMemory)
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("valid_one"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "key", 1, "hash", "alpha beta content"); err != nil {
		t.Fatalf("IndexMemory setup: %v", err)
	}

	if _, err := svc.Search(ctx, events.Actor{PrincipalID: f.PrincipalID, OrgID: "org_other", Kind: "human"}, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha"}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor error = %v, want forbidden", err)
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", OrgID: "org_other"}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("request org mismatch error = %v, want forbidden", err)
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", ProjectID: mustID(t, id.PrefixProject)}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("request project mismatch error = %v, want invalid", err)
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", Mode: SearchMode("bogus")}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("bogus mode error = %v, want invalid", err)
	}
	for _, badLimit := range []int{-1, maxLimit + 1} {
		if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", Limit: badLimit}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
			t.Fatalf("limit %d error = %v, want invalid", badLimit, err)
		}
	}
	for _, q := range []string{"", "   ", "!!! ???"} {
		if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: q}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
			t.Fatalf("query %q error = %v, want invalid", q, err)
		}
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", Mode: ModeVector, QueryEmbedding: []float64{1, 2}}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("short query embedding error = %v, want invalid", err)
	}
	badVec := make([]float64, VectorDimensions)
	badVec[0] = math.NaN()
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", Mode: ModeVector, QueryEmbedding: badVec}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("NaN query embedding error = %v, want invalid", err)
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, mustID(t, id.PrefixProject), SearchRequest{Query: "alpha"}); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project error = %v, want not found", err)
	}
	if _, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "alpha", WorkspaceID: mustID(t, id.PrefixWorkspace)}); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("workspace mismatch error = %v, want not found", err)
	}

	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("bad_blank"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "key2", 2, "hash2", "   "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank content error = %v, want invalid", err)
	}
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("bad_key"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "  ", 2, "hash2", "content"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank key error = %v, want invalid", err)
	}
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("bad_seq"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "key2", 0, "hash2", "content"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("zero revision seq error = %v, want invalid", err)
	}
	if _, err := svc.IndexMemory(ctx, events.Actor{PrincipalID: f.PrincipalID, OrgID: "org_other", Kind: "human"}, metaFor("bad_actor"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "key2", 2, "hash2", "content"); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org IndexMemory error = %v, want forbidden", err)
	}
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("bad_ws"), f.OrgID, mustID(t, id.PrefixWorkspace), f.ProjectID, memID, "key2", 2, "hash2", "content"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("workspace mismatch IndexMemory error = %v, want not found", err)
	}
}
