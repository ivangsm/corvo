package retrieval

import (
	"errors"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestEmbeddingDegradationAndPartialFailure(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	indexWith := func(t *testing.T, svc *Service, memID, key, content string, seq int) IndexResult {
		t.Helper()
		res, err := svc.IndexMemory(ctx, f.Actor, metaFor("emb_"+key), f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, seq, "hash_"+key, content)
		if err != nil {
			t.Fatalf("IndexMemory(%s): %v", key, err)
		}
		return res
	}
	statuses := func(res IndexResult) []string {
		out := make([]string, len(res.Chunks))
		for i, c := range res.Chunks {
			out[i] = c.EmbeddingStatus
		}
		return out
	}

	t.Run("nil embedder pending and lexical fallback", func(t *testing.T) {
		svc := New(s, events.NewWriter(), nil)
		memID := mustID(t, id.PrefixMemory)
		res := indexWith(t, svc, memID, "emb/nil", "pendingtopic webhook retry outbox content", 1)
		if !res.Degraded || res.Embedded != 0 || res.Failed != 0 {
			t.Fatalf("nil embedder result counts = %+v", res)
		}
		if len(res.Chunks) != 1 || res.Chunks[0].EmbeddingStatus != statusPending {
			t.Fatalf("nil embedder chunk statuses = %v", statuses(res))
		}
		if vectors := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(vectors) != 0 {
			t.Fatalf("nil embedder wrote vectors: %#v", vectors)
		}
		lex, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "pendingtopic", Mode: ModeLexical})
		if err != nil || len(lex.Hits) == 0 || lex.Degraded {
			t.Fatalf("nil embedder lexical search = %+v err=%v", lex, err)
		}
		vec, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "pendingtopic", Mode: ModeVector})
		if err != nil {
			t.Fatalf("nil embedder vector search: %v", err)
		}
		if !vec.Degraded || len(vec.Warnings) == 0 || vec.Hits == nil || len(vec.Hits) != 0 {
			t.Fatalf("nil embedder vector result = %+v", vec)
		}
		hyb, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "pendingtopic", Mode: ModeHybrid})
		if err != nil {
			t.Fatalf("nil embedder hybrid search: %v", err)
		}
		if !hyb.Degraded || len(hyb.Warnings) == 0 || len(hyb.Hits) == 0 || hyb.Hits[0].ChunkID != res.Chunks[0].ID {
			t.Fatalf("nil embedder hybrid result = %+v", hyb)
		}
	})

	t.Run("embed error is retryable and non-destructive", func(t *testing.T) {
		emb := &fakeEmbedder{failErr: errors.New("provider down")}
		svc := New(s, events.NewWriter(), emb)
		memID := mustID(t, id.PrefixMemory)
		if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("emb_error"), f.OrgID, f.WorkspaceID, f.ProjectID,
			memID, "emb/error", 1, "hash_emb_error", "errortopic webhook retry content"); err == nil {
			t.Fatalf("IndexMemory with failing provider succeeded, want error")
		}
		if rows := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID}); len(rows) != 0 {
			t.Fatalf("error embedder wrote chunks: %#v", rows)
		}
		if rows := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(rows) != 0 {
			t.Fatalf("error embedder wrote vectors: %#v", rows)
		}
	})

	t.Run("wrong embedder dimensions", func(t *testing.T) {
		emb := &fakeEmbedder{dims: 4}
		svc := New(s, events.NewWriter(), emb)
		memID := mustID(t, id.PrefixMemory)
		res := indexWith(t, svc, memID, "emb/wrongdims", "dimsynctopic content", 1)
		if !res.Degraded || res.Embedded != 0 || res.Failed != 1 {
			t.Fatalf("wrong dims result = %+v", res)
		}
		if statuses(res)[0] != statusFailed {
			t.Fatalf("wrong dims statuses = %v", statuses(res))
		}
		if emb.calls.Load() != 0 {
			t.Fatalf("wrong dims embedder was called %d times", emb.calls.Load())
		}
		if vectors := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(vectors) != 0 {
			t.Fatalf("wrong dims wrote vectors: %#v", vectors)
		}
	})

	t.Run("invalid embedding payloads", func(t *testing.T) {
		for _, mode := range []string{"nan_all", "inf_all", "short_all", "wrong_count", "empty"} {
			emb := &fakeEmbedder{mode: mode}
			svc := New(s, events.NewWriter(), emb)
			memID := mustID(t, id.PrefixMemory)
			key := "emb/" + mode
			res := indexWith(t, svc, memID, key, "invalidpayloadtopic content", 1)
			if !res.Degraded || res.Embedded != 0 || res.Failed != 1 {
				t.Fatalf("mode %s result = %+v", mode, res)
			}
			if statuses(res)[0] != statusFailed {
				t.Fatalf("mode %s statuses = %v", mode, statuses(res))
			}
			if vectors := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(vectors) != 0 {
				t.Fatalf("mode %s wrote vectors: %#v", mode, vectors)
			}
		}
	})

	t.Run("partial failure keeps ready vectors and marks failed chunk", func(t *testing.T) {
		emb := &fakeEmbedder{mode: "nan_second"}
		svc := New(s, events.NewWriter(), emb)
		memID := mustID(t, id.PrefixMemory)
		content := strings.Repeat("partialchunk alpha beta gamma delta ", 70)
		res := indexWith(t, svc, memID, "emb/partial", content, 1)
		if len(res.Chunks) != 2 {
			t.Fatalf("partial test needs 2 chunks, got %d", len(res.Chunks))
		}
		if !res.Degraded || res.Embedded != 1 || res.Failed != 1 {
			t.Fatalf("partial result = %+v", res)
		}
		if res.Chunks[0].EmbeddingStatus != statusReady || res.Chunks[1].EmbeddingStatus != statusFailed {
			t.Fatalf("partial statuses = %v", statuses(res))
		}
		vectorRows := requireRows(t, s, `SELECT chunk_id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID})
		if len(vectorRows) != 1 || vectorRows[0]["chunk_id"] != res.Chunks[0].ID {
			t.Fatalf("partial vector rows = %#v", vectorRows)
		}
	})
}

func TestReindexReplacesOldAndFailedTxPreservesPrevious(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	emb := &fakeEmbedder{}
	svc := New(s, events.NewWriter(), emb)

	memID := mustID(t, id.PrefixMemory)
	key := "docs/reindex"
	rev1, err := svc.IndexMemory(ctx, f.Actor, metaFor("reindex1"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, 1, "hash_rev1", "alphatopic webhook retry uniqueoldtoken")
	if err != nil {
		t.Fatalf("index rev1: %v", err)
	}
	if rev1.Embedded != 1 || len(rev1.Chunks) != 1 {
		t.Fatalf("rev1 result = %+v", rev1)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID}); len(got) != 1 {
		t.Fatalf("rev1 chunks = %#v", got)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(got) != 1 {
		t.Fatalf("rev1 vectors = %#v", got)
	}

	rev2, err := svc.IndexMemory(ctx, f.Actor, metaFor("reindex2"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, 2, "hash_rev2", "betatopic token rotation uniquenewtoken")
	if err != nil {
		t.Fatalf("index rev2: %v", err)
	}
	if rev2.RevisionSeq != 2 || rev2.RevisionHash != "hash_rev2" || len(rev2.Chunks) != 1 || rev2.Chunks[0].RevisionSeq != 2 {
		t.Fatalf("rev2 result = %+v", rev2)
	}
	chunkRows := requireRows(t, s, `SELECT record::id(id) AS id, revision_seq, revision_hash, chunk_index FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(chunkRows) != 1 || chunkRows[0]["revision_hash"] != "hash_rev2" || chunkRows[0]["id"] != rev2.Chunks[0].ID {
		t.Fatalf("rev2 chunk rows = %#v", chunkRows)
	}
	vecRows := requireRows(t, s, `SELECT chunk_id, revision_seq, revision_hash FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(vecRows) != 1 || vecRows[0]["revision_hash"] != "hash_rev2" || vecRows[0]["chunk_id"] != rev2.Chunks[0].ID {
		t.Fatalf("rev2 vector rows = %#v", vecRows)
	}

	oldSearch, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniqueoldtoken", Mode: ModeLexical})
	if err != nil || len(oldSearch.Hits) != 0 {
		t.Fatalf("old revision still searchable: %+v err=%v", oldSearch, err)
	}
	newSearch, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniquenewtoken", Mode: ModeLexical})
	if err != nil || len(newSearch.Hits) != 1 {
		t.Fatalf("new revision lexical search = %+v err=%v", newSearch, err)
	}
	if newSearch.Hits[0].RevisionSeq != 2 || newSearch.Hits[0].RevisionHash != "hash_rev2" || newSearch.Hits[0].MemoryID != memID {
		t.Fatalf("new revision hit metadata = %+v", newSearch.Hits[0])
	}
	vecSearch, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		Query: "uniquenewtoken", Mode: ModeVector,
		QueryEmbedding: explicitVector(VectorDimensions, map[int]float64{25: 1}),
	})
	if err != nil || len(vecSearch.Hits) != 1 || vecSearch.Hits[0].RevisionHash != "hash_rev2" {
		t.Fatalf("new revision vector search = %+v err=%v", vecSearch, err)
	}

	auditBefore := countRows(t, s, "audit_event")
	outboxBefore := countRows(t, s, "outbox_event")

	// Force a rollback inside the transaction by omitting the required event
	// request ID: the old chunks/vectors must remain intact.
	_, err = svc.IndexMemory(ctx, f.Actor, events.Meta{}, f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, 3, "hash_rev3", "uniquerev3token content")
	if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("rollback index error = %v, want invalid", err)
	}
	if countRows(t, s, "audit_event") != auditBefore || countRows(t, s, "outbox_event") != outboxBefore {
		t.Fatalf("failed transaction wrote audit/outbox")
	}
	chunkRows = requireRows(t, s, `SELECT record::id(id) AS id, revision_seq, revision_hash FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(chunkRows) != 1 || chunkRows[0]["revision_hash"] != "hash_rev2" {
		t.Fatalf("rollback did not preserve previous chunks: %#v", chunkRows)
	}
	vecRows = requireRows(t, s, `SELECT chunk_id, revision_hash FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(vecRows) != 1 || vecRows[0]["revision_hash"] != "hash_rev2" {
		t.Fatalf("rollback did not preserve previous vectors: %#v", vecRows)
	}
	rev3Search, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniquerev3token", Mode: ModeLexical})
	if err != nil || len(rev3Search.Hits) != 0 {
		t.Fatalf("rolled back revision searchable: %+v err=%v", rev3Search, err)
	}
	stillRev2, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniquenewtoken", Mode: ModeLexical})
	if err != nil || len(stillRev2.Hits) != 1 || stillRev2.Hits[0].RevisionHash != "hash_rev2" {
		t.Fatalf("previous revision lost after rollback: %+v err=%v", stillRev2, err)
	}

	// Failed transaction for a new memory leaves no partial rows.
	newMemID := mustID(t, id.PrefixMemory)
	chunkCountBefore := countRows(t, s, "memory_chunk")
	if _, err := svc.IndexMemory(ctx, f.Actor, events.Meta{}, f.OrgID, f.WorkspaceID, f.ProjectID, newMemID, "docs/newfail", 1, "hash_new", "partialnew content"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("new rollback index error = %v, want invalid", err)
	}
	if countRows(t, s, "memory_chunk") != chunkCountBefore {
		t.Fatalf("failed new index left chunks")
	}
	if rows := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": newMemID}); len(rows) != 0 {
		t.Fatalf("failed new index rows = %#v", rows)
	}

	// Reindexing with a failing embedder returns an error and must not
	// destructively replace the previous revision's chunks or vectors.
	failSvc := New(s, events.NewWriter(), &fakeEmbedder{failErr: errors.New("down")})
	if _, err := failSvc.IndexMemory(ctx, f.Actor, metaFor("reindexfail"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, key, 3, "hash_rev3", "uniquerev3token betatopic content"); err == nil {
		t.Fatalf("reindex with failing embedder succeeded, want error")
	}
	chunkRows = requireRows(t, s, `SELECT record::id(id) AS id, revision_seq, revision_hash, text FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(chunkRows) != 1 || chunkRows[0]["revision_hash"] != "hash_rev2" {
		t.Fatalf("failed reindex clobbered previous chunks: %#v", chunkRows)
	}
	vecRows = requireRows(t, s, `SELECT chunk_id, revision_hash FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(vecRows) != 1 || vecRows[0]["revision_hash"] != "hash_rev2" {
		t.Fatalf("failed reindex clobbered previous vectors: %#v", vecRows)
	}
	lex4, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniquerev3token", Mode: ModeLexical})
	if err != nil || len(lex4.Hits) != 0 {
		t.Fatalf("failed revision became searchable: %+v err=%v", lex4, err)
	}
	stillPrev, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{Query: "uniquenewtoken", Mode: ModeLexical})
	if err != nil || len(stillPrev.Hits) != 1 || stillPrev.Hits[0].RevisionHash != "hash_rev2" {
		t.Fatalf("previous revision lost after failed reindex: %+v err=%v", stillPrev, err)
	}
}
