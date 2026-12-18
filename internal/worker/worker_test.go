package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/embeddings"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWorkerProcessOnceIndexesStoredMemory(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	stored := storeMemory(t, ctx, f, "docs/webhook", "webhook retry outbox delivery uniquealpha term", nil)
	w := f.newWorker(t, f.Retrieval)

	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if res.Orgs != 1 || res.EventsProcessed != 1 || res.MemoriesIndexed != 1 ||
		res.MemoriesRemoved != 0 || res.Skipped != 0 || res.Errors != 0 {
		t.Fatalf("ProcessOnce result = %+v", res)
	}

	chunks := requireRows(t, s,
		`SELECT record::id(id) AS id, memory_id, memory_key, revision_seq, revision_hash,
			embedding_status, text
		 FROM memory_chunk WHERE org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"org_id": f.OrgID, "project_id": f.ProjectID})
	if len(chunks) != 1 {
		t.Fatalf("chunks = %#v, want 1", chunks)
	}
	if chunks[0]["memory_id"] != stored.Memory.ID || chunks[0]["memory_key"] != "docs/webhook" ||
		chunks[0]["revision_hash"] != stored.Memory.HeadHash || chunks[0]["embedding_status"] != "ready" {
		t.Fatalf("unexpected chunk row: %#v", chunks[0])
	}
	if rev, ok := intValue(chunks[0]["revision_seq"]); !ok || rev != 1 {
		t.Fatalf("chunk revision_seq = %#v", chunks[0]["revision_seq"])
	}
	vectors := requireRows(t, s,
		`SELECT chunk_id, revision_hash, embedding_model, dimensions FROM memory_chunk_vector
		 WHERE org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"org_id": f.OrgID, "project_id": f.ProjectID})
	if len(vectors) != 1 || vectors[0]["revision_hash"] != stored.Memory.HeadHash ||
		vectors[0]["embedding_model"] != "fake-worker-embed-v1" {
		t.Fatalf("vector rows = %#v", vectors)
	}

	for _, mode := range []retrieval.SearchMode{retrieval.ModeLexical, retrieval.ModeVector, retrieval.ModeHybrid} {
		searchRes := search(t, ctx, f, "webhook", mode)
		if searchRes.Degraded {
			t.Fatalf("%s search degraded: %+v", mode, searchRes)
		}
		if len(searchRes.Hits) != 1 || searchRes.Hits[0].MemoryKey != "docs/webhook" ||
			searchRes.Hits[0].MemoryID != stored.Memory.ID ||
			searchRes.Hits[0].RevisionHash != stored.Memory.HeadHash ||
			searchRes.Hits[0].Text != stored.Memory.Content {
			t.Fatalf("%s search hits = %+v", mode, searchRes.Hits)
		}
	}

	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	cursors := requireRows(t, s,
		`SELECT record::id(id) AS id, worker, org_id, last_sequence, type::string(updated_at) AS updated_at
		 FROM worker_cursor;`, nil)
	if len(cursors) != 1 {
		t.Fatalf("cursor rows = %#v", cursors)
	}
	cursor := cursors[0]
	if cursor["id"] != "memory_indexer:"+f.OrgID || cursor["worker"] != "memory_indexer" ||
		cursor["org_id"] != f.OrgID || cursor["updated_at"] == "" {
		t.Fatalf("unexpected cursor row: %#v", cursor)
	}
	if seq, ok := intValue(cursor["last_sequence"]); !ok || seq != 1 {
		t.Fatalf("cursor last_sequence = %#v, want 1", cursor["last_sequence"])
	}

	// IndexMemory emits a memory.indexed outbox event; the next cycle skips it
	// and advances the cursor without rewriting chunks.
	next, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("second ProcessOnce: %v", err)
	}
	if next.EventsProcessed != 1 || next.Skipped != 1 || next.MemoriesIndexed != 0 || next.Errors != 0 {
		t.Fatalf("second ProcessOnce result = %+v", next)
	}
	idle, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("third ProcessOnce: %v", err)
	}
	if idle.EventsProcessed != 0 || idle.Errors != 0 {
		t.Fatalf("third ProcessOnce result = %+v", idle)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("unexpected rows after skip cycle: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
}

func TestWorkerUpdateArchiveRestoreLifecycle(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	first := storeMemory(t, ctx, f, "docs/lifecycle", "uniqueoldword webhook retry", nil)
	w := f.newWorker(t, f.Retrieval)
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatalf("initial ProcessOnce: %v", err)
	}
	processUntilIdle(t, w, ctx)

	// Update memory: new revision event replaces chunks and revision metadata.
	updated := storeMemory(t, ctx, f, "docs/lifecycle", "uniquenewword rotation token", &first.Memory.HeadHash)
	lifecycleRes := processUntilIdle(t, w, ctx)
	if lifecycleRes.MemoriesIndexed != 1 {
		t.Fatalf("update process result = %+v", lifecycleRes)
	}
	chunks := requireRows(t, s,
		`SELECT revision_seq, revision_hash, text, embedding_status FROM memory_chunk WHERE memory_id = $id;`,
		map[string]any{"id": first.Memory.ID})
	if len(chunks) != 1 {
		t.Fatalf("chunks after update = %#v", chunks)
	}
	if seq, ok := intValue(chunks[0]["revision_seq"]); !ok || seq != 2 ||
		chunks[0]["revision_hash"] != updated.Memory.HeadHash ||
		chunks[0]["text"] != updated.Memory.Content ||
		chunks[0]["embedding_status"] != "ready" {
		t.Fatalf("chunk after update = %#v", chunks[0])
	}
	vectors := requireRows(t, s, `SELECT revision_hash FROM memory_chunk_vector WHERE memory_id = $id;`,
		map[string]any{"id": first.Memory.ID})
	if len(vectors) != 1 || vectors[0]["revision_hash"] != updated.Memory.HeadHash {
		t.Fatalf("vectors after update = %#v", vectors)
	}
	if hits := search(t, ctx, f, "uniqueoldword", retrieval.ModeLexical); len(hits.Hits) != 0 {
		t.Fatalf("old content still searchable: %+v", hits.Hits)
	}
	lex := search(t, ctx, f, "uniquenewword", retrieval.ModeLexical)
	if len(lex.Hits) != 1 || lex.Hits[0].MemoryKey != "docs/lifecycle" ||
		lex.Hits[0].RevisionSeq != 2 || lex.Hits[0].RevisionHash != updated.Memory.HeadHash {
		t.Fatalf("new lexical search = %+v", lex)
	}
	vec := search(t, ctx, f, "uniquenewword", retrieval.ModeVector)
	if len(vec.Hits) != 1 || vec.Hits[0].MemoryKey != "docs/lifecycle" || vec.Hits[0].RevisionSeq != 2 {
		t.Fatalf("new vector search = %+v", vec)
	}
	hyb := search(t, ctx, f, "uniquenewword", retrieval.ModeHybrid)
	if len(hyb.Hits) != 1 || hyb.Hits[0].MemoryKey != "docs/lifecycle" || hyb.Hits[0].RevisionSeq != 2 {
		t.Fatalf("new hybrid search = %+v", hyb)
	}

	// Archive removes all chunks and vectors; search stops returning the key.
	archiveMemory(t, ctx, f, "docs/lifecycle", "no longer needed")
	archiveRes := processUntilIdle(t, w, ctx)
	if archiveRes.MemoriesRemoved != 1 || archiveRes.MemoriesIndexed != 0 {
		t.Fatalf("archive process result = %+v", archiveRes)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": first.Memory.ID}); len(got) != 0 {
		t.Fatalf("chunks after archive = %#v", got)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": first.Memory.ID}); len(got) != 0 {
		t.Fatalf("vectors after archive = %#v", got)
	}
	for _, mode := range []retrieval.SearchMode{retrieval.ModeLexical, retrieval.ModeVector, retrieval.ModeHybrid} {
		res := search(t, ctx, f, "uniquenewword", mode)
		if res.Degraded {
			t.Fatalf("%s search after archive degraded: %+v", mode, res)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("%s search after archive hits = %+v", mode, res.Hits)
		}
	}
	if cursor := cursorFor(t, s, "memory_indexer", f.OrgID); cursor != 5 {
		t.Fatalf("cursor after archive = %d, want 5", cursor)
	}

	// Restore reindexes the current head revision.
	restoreMemory(t, ctx, f, "docs/lifecycle")
	restoreRes := processUntilIdle(t, w, ctx)
	if restoreRes.MemoriesIndexed != 1 || restoreRes.MemoriesRemoved != 0 {
		t.Fatalf("restore process result = %+v", restoreRes)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("rows after restore: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	for _, mode := range []retrieval.SearchMode{retrieval.ModeLexical, retrieval.ModeVector, retrieval.ModeHybrid} {
		res := search(t, ctx, f, "uniquenewword", mode)
		if len(res.Hits) != 1 || res.Hits[0].MemoryKey != "docs/lifecycle" ||
			res.Hits[0].RevisionHash != updated.Memory.HeadHash {
			t.Fatalf("%s search after restore = %+v", mode, res)
		}
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain after lifecycle: %v", err)
	}
}

func cursorFor(t *testing.T, s *store.Store, workerName, orgID string) int {
	t.Helper()
	rows := requireRows(t, s,
		`SELECT last_sequence FROM worker_cursor WHERE worker = $worker AND org_id = $org_id LIMIT 1;`,
		map[string]any{"worker": workerName, "org_id": orgID})
	if len(rows) != 1 {
		t.Fatalf("cursor rows for %s/%s = %#v", workerName, orgID, rows)
	}
	seq, ok := intValue(rows[0]["last_sequence"])
	if !ok {
		t.Fatalf("cursor last_sequence decode: %#v", rows[0])
	}
	return seq
}

func TestWorkerSkipsNonMemoryAndPermanentPayloadErrors(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	appendOutboxEvent(t, s, f.OrgID, "project.created", map[string]any{"organization_id": f.OrgID})
	appendOutboxEvent(t, s, f.OrgID, "memory.stored", "{not json")
	appendOutboxEvent(t, s, f.OrgID, "memory.stored", map[string]any{
		"organization_id": "org_other_tenant",
		"project_id":      f.ProjectID,
		"key":             "docs/missing",
	})
	appendOutboxEvent(t, s, f.OrgID, "memory.stored", map[string]any{
		"organization_id": f.OrgID,
		"project_id":      f.ProjectID,
		"key":             "docs/missing",
	})
	appendOutboxEvent(t, s, f.OrgID, "memory.archived", map[string]any{
		"organization_id": f.OrgID,
		"project_id":      "",
		"memory_id":       "mem_missing",
	})
	var logs syncBuffer
	w := f.newWorker(t, f.Retrieval, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if res.Orgs != 1 || res.EventsProcessed != 5 || res.Skipped != 5 ||
		res.MemoriesIndexed != 0 || res.MemoriesRemoved != 0 || res.Errors != 0 {
		t.Fatalf("result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", f.OrgID) != 5 {
		t.Fatalf("cursor = %d, want 5", cursorFor(t, s, "memory_indexer", f.OrgID))
	}
	if countRows(t, s, "memory_chunk") != 0 || countRows(t, s, "memory_chunk_vector") != 0 {
		t.Fatalf("unexpected indexed rows")
	}
	if out := logs.String(); !strings.Contains(out, "memory indexer skipped event") {
		t.Fatalf("skip log missing: %s", out)
	}
}

func TestWorkerMultipleOrgsIndependentCursors(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f1 := seedTenant(t, s)
	f2 := seedTenant(t, s)
	storeMemory(t, ctx, f1, "docs/one", "orgone alpha uniqueone", nil)
	storeMemory(t, ctx, f2, "docs/two", "orgtwo beta uniquetwo", nil)
	w := f1.newWorker(t, f1.Retrieval)

	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if res.Orgs != 2 || res.EventsProcessed != 2 || res.MemoriesIndexed != 2 || res.Skipped != 0 || res.Errors != 0 {
		t.Fatalf("first ProcessOnce result = %+v", res)
	}
	if countRows(t, s, "memory_chunk") != 2 || countRows(t, s, "memory_chunk_vector") != 2 {
		t.Fatalf("rows after first cycle: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	if cursorFor(t, s, "memory_indexer", f1.OrgID) != 1 || cursorFor(t, s, "memory_indexer", f2.OrgID) != 1 {
		t.Fatalf("org cursors = %d/%d, want 1/1",
			cursorFor(t, s, "memory_indexer", f1.OrgID), cursorFor(t, s, "memory_indexer", f2.OrgID))
	}

	// Org 2 advances further while org 1 only skips its own memory.indexed
	// event; sequences are per org and must never cross-skip.
	storeMemory(t, ctx, f2, "docs/two-b", "orgtwo gamma uniquethree", nil)
	second, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("second ProcessOnce: %v", err)
	}
	if second.Orgs != 2 || second.MemoriesIndexed != 1 || second.Errors != 0 {
		t.Fatalf("second ProcessOnce result = %+v", second)
	}
	if cursorFor(t, s, "memory_indexer", f1.OrgID) != 2 || cursorFor(t, s, "memory_indexer", f2.OrgID) != 3 {
		t.Fatalf("org cursors = %d/%d, want 2/3",
			cursorFor(t, s, "memory_indexer", f1.OrgID), cursorFor(t, s, "memory_indexer", f2.OrgID))
	}
	if countRows(t, s, "memory_chunk") != 3 || countRows(t, s, "memory_chunk_vector") != 3 {
		t.Fatalf("rows after second cycle: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	if hits := search(t, ctx, f2, "uniquethree", retrieval.ModeLexical); len(hits.Hits) != 1 || hits.Hits[0].MemoryKey != "docs/two-b" {
		t.Fatalf("org2 new memory lexical search = %+v", hits)
	}
	if hits := search(t, ctx, f2, "uniquethree", retrieval.ModeHybrid); len(hits.Hits) == 0 || !hitContainsKey(hits.Hits, "docs/two-b") {
		t.Fatalf("org2 new memory hybrid search = %+v", hits)
	}
}

func TestWorkerIdempotentReplayWithMissingOrLaggingCursor(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	storeMemory(t, ctx, f, "docs/idempotent", "idempotenttopic unique replay content", nil)
	w := f.newWorker(t, f.Retrieval)
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatalf("initial ProcessOnce: %v", err)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("initial rows unexpected")
	}

	// Simulate losing the durable cursor (crash/restart without checkpoint):
	// the pre-existing memory.stored event is replayed idempotently.
	requireExec(t, s, `DELETE worker_cursor WHERE org_id = $org_id;`, map[string]any{"org_id": f.OrgID})
	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("replay ProcessOnce: %v", err)
	}
	if res.MemoriesIndexed != 1 || res.Errors != 0 {
		t.Fatalf("replay result = %+v", res)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("duplicate rows after replay: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	if hits := search(t, ctx, f, "idempotenttopic", retrieval.ModeHybrid); len(hits.Hits) != 1 {
		t.Fatalf("search after replay hits = %+v", hits.Hits)
	}

	// Simulate a lagging cursor: rewind to 0 and replay all stored events.
	requireExec(t, s, `UPDATE worker_cursor SET last_sequence = 0 WHERE worker = 'memory_indexer' AND org_id = $org_id;`,
		map[string]any{"org_id": f.OrgID})
	processUntilIdle(t, w, ctx)
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("duplicate rows after lagging replay: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
	if hits := search(t, ctx, f, "idempotenttopic", retrieval.ModeHybrid); len(hits.Hits) != 1 {
		t.Fatalf("search after lagging replay hits = %+v", hits.Hits)
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain after replay: %v", err)
	}
}

func TestWorkerDegradedEmbeddingsStillAdvanceAndLexicalWorks(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)

	t.Run("transient failed embeddings retry without advancing cursor", func(t *testing.T) {
		failing := retrieval.New(s, events.NewWriter(), &failingEmbedder{err: errors.New("provider down")})
		ff := f
		ff.Retrieval = failing
		w := ff.newWorker(t, failing)
		storeMemory(t, ctx, ff, "docs/degraded", "lexicalonlytopic content for fallback", nil)
		res, err := w.ProcessOnce(ctx)
		if err == nil {
			t.Fatalf("ProcessOnce with failing provider succeeded, want transient error")
		}
		if res.MemoriesIndexed != 0 || res.Errors != 1 || res.EventsProcessed != 0 {
			t.Fatalf("failed cycle result = %+v", res)
		}
		if cursorFor(t, s, "memory_indexer", ff.OrgID) != 0 {
			t.Fatalf("cursor advanced past failed event: %d", cursorFor(t, s, "memory_indexer", ff.OrgID))
		}
		if got := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_key = 'docs/degraded';`, nil); len(got) != 0 {
			t.Fatalf("chunks written on failed indexing: %#v", got)
		}
		if got := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_key = 'docs/degraded';`, nil); len(got) != 0 {
			t.Fatalf("vectors written on failed indexing: %#v", got)
		}

		healthy := f.newWorker(t, f.Retrieval)
		retry, err := healthy.ProcessOnce(ctx)
		if err != nil {
			t.Fatalf("retry ProcessOnce: %v", err)
		}
		if retry.MemoriesIndexed != 1 || retry.Errors != 0 || retry.EventsProcessed != 1 {
			t.Fatalf("retry result = %+v", retry)
		}
		if cursorFor(t, s, "memory_indexer", ff.OrgID) != 1 {
			t.Fatalf("cursor after retry = %d, want 1", cursorFor(t, s, "memory_indexer", ff.OrgID))
		}
		lex := search(t, ctx, f, "lexicalonlytopic", retrieval.ModeLexical)
		if len(lex.Hits) != 1 || lex.Hits[0].MemoryKey != "docs/degraded" {
			t.Fatalf("lexical search after retry = %+v", lex)
		}
		vec := search(t, ctx, f, "lexicalonlytopic", retrieval.ModeVector)
		if vec.Degraded || len(vec.Hits) != 1 || vec.Hits[0].MemoryKey != "docs/degraded" {
			t.Fatalf("vector search after retry = %+v", vec)
		}
	})

	t.Run("nil embedder pending", func(t *testing.T) {
		f2 := seedTenant(t, s)
		noEmbedder := retrieval.New(s, events.NewWriter(), nil)
		f2.Retrieval = noEmbedder
		w := f2.newWorker(t, noEmbedder)
		storeMemory(t, ctx, f2, "docs/nil-embedder", "pendingembedder lexical fallback", nil)
		res, err := w.ProcessOnce(ctx)
		if err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
		if res.MemoriesIndexed != 1 || res.Errors != 0 {
			t.Fatalf("result = %+v", res)
		}
		chunks := requireRows(t, s, `SELECT embedding_status FROM memory_chunk WHERE memory_key = 'docs/nil-embedder';`, nil)
		if len(chunks) != 1 || chunks[0]["embedding_status"] != "pending" {
			t.Fatalf("chunks = %#v", chunks)
		}
		if cursorFor(t, s, "memory_indexer", f2.OrgID) != 1 {
			t.Fatalf("cursor did not advance")
		}
		lex := search(t, ctx, f2, "pendingembedder", retrieval.ModeLexical)
		if len(lex.Hits) != 1 {
			t.Fatalf("lexical search = %+v", lex)
		}
	})
}

func TestWorkerEmbeddingProvider500RetriesThen200(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)

	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, `{"error":{"message":"provider overloaded"}}`, http.StatusInternalServerError)
			return
		}
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		vec := make([]float64, retrieval.VectorDimensions)
		vec[0] = 1
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"embedding": vec, "index": i}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	client, err := embeddings.NewOpenAICompatible(embeddings.Config{
		BaseURL: srv.URL,
		Model:   "test-embed",
		APIKey:  "test-key",
	})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	ret := retrieval.New(s, events.NewWriter(), client)
	f.Retrieval = ret
	w := f.newWorker(t, ret)
	storeMemory(t, ctx, f, "docs/http-retry", "httpretrytopic webhook retry content", nil)

	res, err := w.ProcessOnce(ctx)
	if err == nil {
		t.Fatal("first ProcessOnce should return transient provider error")
	}
	if res.Errors != 1 || res.EventsProcessed != 0 || res.MemoriesIndexed != 0 {
		t.Fatalf("failed cycle result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", f.OrgID) != 0 {
		t.Fatalf("cursor advanced after 500: %d", cursorFor(t, s, "memory_indexer", f.OrgID))
	}
	if countRows(t, s, "memory_chunk") != 0 || countRows(t, s, "memory_chunk_vector") != 0 {
		t.Fatalf("rows written after provider 500: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}

	res, err = w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("retry ProcessOnce after provider recovery: %v", err)
	}
	if res.Errors != 0 || res.MemoriesIndexed != 1 || res.EventsProcessed != 1 {
		t.Fatalf("recovery result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", f.OrgID) != 1 {
		t.Fatalf("cursor after recovery = %d, want 1", cursorFor(t, s, "memory_indexer", f.OrgID))
	}
	chunks := requireRows(t, s, `SELECT embedding_status FROM memory_chunk WHERE memory_key = 'docs/http-retry';`, nil)
	if len(chunks) != 1 || chunks[0]["embedding_status"] != "ready" {
		t.Fatalf("chunks after recovery = %#v", chunks)
	}
	if vectors := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_key = 'docs/http-retry';`, nil); len(vectors) != 1 {
		t.Fatalf("vectors after recovery = %#v, want 1", vectors)
	}
}

func TestWorkerDedupesMemoryEventsInBatch(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	emb := &fakeEmbedder{}
	ret := retrieval.New(s, events.NewWriter(), emb)
	f.Retrieval = ret
	first := storeMemory(t, ctx, f, "docs/dedupe", "dedupeold uniqueold token", nil)
	updated := storeMemory(t, ctx, f, "docs/dedupe", "dedupenew uniquenew token", &first.Memory.HeadHash)

	w := f.newWorker(t, ret)
	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if res.MemoriesIndexed != 1 || res.Skipped != 1 || res.EventsProcessed != 2 || res.Errors != 0 {
		t.Fatalf("dedupe result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", f.OrgID) != 2 {
		t.Fatalf("cursor after dedupe = %d, want 2", cursorFor(t, s, "memory_indexer", f.OrgID))
	}
	if calls := emb.calls.Load(); calls != 1 {
		t.Fatalf("embedding calls = %d, want 1 for superseded duplicate events", calls)
	}
	chunks := requireRows(t, s, `SELECT revision_hash, text FROM memory_chunk WHERE memory_id = $id;`,
		map[string]any{"id": updated.Memory.ID})
	if len(chunks) != 1 || chunks[0]["revision_hash"] != updated.Memory.HeadHash || chunks[0]["text"] != updated.Memory.Content {
		t.Fatalf("chunks after dedupe = %#v", chunks)
	}

	// Rewinding the cursor replays events, but the up-to-date index check avoids
	// redundant embedding/indexation writes.
	requireExec(t, s, `UPDATE worker_cursor SET last_sequence = 0 WHERE worker = 'memory_indexer' AND org_id = $org_id;`,
		map[string]any{"org_id": f.OrgID})
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatalf("replay ProcessOnce: %v", err)
	}
	if calls := emb.calls.Load(); calls != 1 {
		t.Fatalf("embedding calls after replay = %d, want 1", calls)
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("rows after replay: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
}

func TestWorkerTransientErrorRetainsCursorAndRetries(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	storeMemory(t, ctx, f, "docs/transient", "transienttopic content", nil)

	// A retrieval service without a store produces a transient (non-apperr)
	// indexing failure after the memory lookup succeeds.
	broken := retrieval.New(nil, events.NewWriter(), &fakeEmbedder{})
	brokenWorker := f.newWorker(t, broken)
	res, err := brokenWorker.ProcessOnce(ctx)
	if err == nil {
		t.Fatal("expected transient error, got nil")
	}
	if res.Errors != 1 || res.EventsProcessed != 0 || res.MemoriesIndexed != 0 {
		t.Fatalf("result = %+v", res)
	}
	cursors := requireRows(t, s,
		`SELECT last_sequence FROM worker_cursor WHERE worker = 'memory_indexer' AND org_id = $org_id;`,
		map[string]any{"org_id": f.OrgID})
	if len(cursors) != 1 {
		t.Fatalf("cursor rows = %#v", cursors)
	}
	if seq, ok := intValue(cursors[0]["last_sequence"]); !ok || seq != 0 {
		t.Fatalf("cursor advanced on transient error: %#v", cursors[0])
	}
	if countRows(t, s, "memory_chunk") != 0 {
		t.Fatalf("chunk written despite failure")
	}

	// Retrying the same event with a healthy retrieval service succeeds and
	// advances the cursor; no duplicate rows.
	healthy := f.newWorker(t, f.Retrieval)
	retry, err := healthy.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("retry ProcessOnce: %v", err)
	}
	if retry.Errors != 0 || retry.EventsProcessed != 1 || retry.MemoriesIndexed != 1 {
		t.Fatalf("retry result = %+v", retry)
	}
	if cursorFor(t, s, "memory_indexer", f.OrgID) != 1 {
		t.Fatalf("cursor after retry = %d, want 1", cursorFor(t, s, "memory_indexer", f.OrgID))
	}
	if countRows(t, s, "memory_chunk") != 1 || countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("rows after retry: chunks=%d vectors=%d",
			countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}
}

func TestWorkerRunProcessesCancelsAndRetries(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	storeMemory(t, ctx, f, "docs/run", "runworkertopic content", nil)
	var logs syncBuffer
	w := f.newWorker(t, f.Retrieval, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(runCtx) }()

	deadline := time.Now().Add(5 * time.Second)
	for countRows(t, s, "memory_chunk") == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("worker Run did not index memory in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error on cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop promptly after cancellation")
	}
	if countRows(t, s, "memory_chunk_vector") != 1 {
		t.Fatalf("vectors after Run = %d", countRows(t, s, "memory_chunk_vector"))
	}

	t.Run("returns nil when already canceled", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		if err := w.Run(canceledCtx); err != nil {
			t.Fatalf("Run canceled: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Run canceled took %v", elapsed)
		}
	})

	t.Run("logs transient errors and stops on cancellation", func(t *testing.T) {
		f2 := seedTenant(t, s)
		broken := retrieval.New(nil, events.NewWriter(), &fakeEmbedder{})
		var errLogs syncBuffer
		bw := f2.newWorker(t, broken, func(cfg *Config) {
			cfg.PollInterval = 5 * time.Millisecond
			cfg.Logger = slog.New(slog.NewTextHandler(&errLogs, nil))
		})
		storeMemory(t, ctx, f2, "docs/run-error", "runerrortopic content", nil)
		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- bw.Run(runCtx) }()
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(errLogs.String(), "memory indexer cycle failed") {
			if time.Now().After(deadline) {
				cancel()
				t.Fatalf("worker did not log transient errors: %s", errLogs.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run returned error on cancellation: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not stop promptly after cancellation")
		}
		if cursorFor(t, s, "memory_indexer", f2.OrgID) != 0 {
			t.Fatalf("cursor advanced on transient errors")
		}
	})
}

func TestWorkerValidationDefaultsAndBackoff(t *testing.T) {
	s := newTestStore(t, 4)
	f := seedTenant(t, s)

	if _, err := New(Config{}); err == nil {
		t.Fatal("New with empty config should fail")
	}
	if _, err := New(Config{Store: s}); err == nil {
		t.Fatal("New without memory should fail")
	}
	if _, err := New(Config{Store: s, Memory: f.Memory}); err == nil {
		t.Fatal("New without retrieval should fail")
	}
	base := Config{Store: s, Memory: f.Memory, Retrieval: f.Retrieval}
	if _, err := New(func() Config { c := base; c.PollInterval = -time.Millisecond; return c }()); err == nil {
		t.Fatal("negative poll interval should fail")
	}
	if _, err := New(func() Config { c := base; c.BatchSize = -1; return c }()); err == nil {
		t.Fatal("negative batch size should fail")
	}
	if _, err := New(func() Config { c := base; c.BatchSize = maxBatchSize + 1; return c }()); err == nil {
		t.Fatal("oversized batch size should fail")
	}
	if _, err := New(func() Config { c := base; c.WorkerName = "bad\nname"; return c }()); err == nil {
		t.Fatal("control character worker name should fail")
	}

	w, err := New(base)
	if err != nil {
		t.Fatalf("New defaults: %v", err)
	}
	if w.pollInterval != time.Second {
		t.Errorf("default poll interval = %v", w.pollInterval)
	}
	if w.batchSize != 100 {
		t.Errorf("default batch size = %d", w.batchSize)
	}
	if w.name != "memory_indexer" {
		t.Errorf("default worker name = %q", w.name)
	}
	if w.logger == nil {
		t.Error("default logger is nil")
	}

	customCfg := base
	customCfg.PollInterval = 10 * time.Millisecond
	customCfg.BatchSize = 7
	customCfg.WorkerName = " custom_worker "
	custom, err := New(customCfg)
	if err != nil {
		t.Fatalf("New custom: %v", err)
	}
	if custom.pollInterval != 10*time.Millisecond || custom.batchSize != 7 || custom.name != "custom_worker" {
		t.Fatalf("custom worker fields = %+v", custom)
	}
	if got := custom.backoff(1); got != 10*time.Millisecond {
		t.Errorf("backoff(1) = %v", got)
	}
	if got := custom.backoff(2); got != 20*time.Millisecond {
		t.Errorf("backoff(2) = %v", got)
	}
	if got := custom.backoff(100); got != maxBackoff {
		t.Errorf("backoff(100) = %v, want %v", got, maxBackoff)
	}
}

func TestWorkerCursorSchemaUniqueAndTenantScope(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("idempotent ApplyMigrations: %v", err)
	}
	fA := seedTenant(t, s)
	fB := seedTenant(t, s)
	w := fA.newWorker(t, fA.Retrieval)

	// A stored event with a mismatched payload organization_id is skipped.
	appendOutboxEvent(t, s, fA.OrgID, "memory.stored", map[string]any{
		"organization_id": fB.OrgID,
		"project_id":      fB.ProjectID,
		"key":             "docs/foreign",
	})
	res, err := w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce mismatch: %v", err)
	}
	if res.EventsProcessed != 1 || res.Skipped != 1 || res.MemoriesIndexed != 0 {
		t.Fatalf("mismatched org result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", fA.OrgID) != 1 {
		t.Fatalf("cursor did not advance for skipped foreign event")
	}
	if countRows(t, s, "memory_chunk") != 0 {
		t.Fatalf("foreign event indexed rows")
	}

	// A stored event pointing at another tenant's project/key is stale and
	// skipped without creating rows.
	appendOutboxEvent(t, s, fA.OrgID, "memory.stored", map[string]any{
		"organization_id": fA.OrgID,
		"project_id":      fB.ProjectID,
		"key":             "docs/foreign",
	})
	res, err = w.ProcessOnce(ctx)
	if err != nil {
		t.Fatalf("ProcessOnce cross-tenant: %v", err)
	}
	if res.EventsProcessed != 1 || res.Skipped != 1 || res.MemoriesIndexed != 0 {
		t.Fatalf("cross-tenant result = %+v", res)
	}
	if cursorFor(t, s, "memory_indexer", fA.OrgID) != 2 {
		t.Fatalf("cursor after cross-tenant event = %d, want 2", cursorFor(t, s, "memory_indexer", fA.OrgID))
	}

	// Cursor uniqueness is enforced per (worker, org_id) and IDs are opaque.
	rows := requireRows(t, s,
		`SELECT record::id(id) AS id, worker, org_id, last_sequence, type::string(updated_at) AS updated_at
		 FROM worker_cursor WHERE org_id = $org_id;`, map[string]any{"org_id": fA.OrgID})
	if len(rows) != 1 || rows[0]["id"] != "memory_indexer:"+fA.OrgID || rows[0]["updated_at"] == "" {
		t.Fatalf("cursor row = %#v", rows)
	}
	if err := s.Exec(ctx,
		`CREATE worker_cursor SET id = $id, worker = 'memory_indexer', org_id = $org_id, last_sequence = 0;`,
		map[string]any{"id": "duplicate_cursor_id", "org_id": fA.OrgID}); err == nil {
		t.Fatal("duplicate (worker, org_id) cursor insert succeeded")
	}
	if err := s.Exec(ctx,
		`CREATE worker_cursor SET id = $id, worker = 'other_worker', org_id = $org_id, last_sequence = 0;`,
		map[string]any{"id": "other_worker:" + fA.OrgID, "org_id": fA.OrgID}); err != nil {
		t.Fatalf("different worker cursor insert failed: %v", err)
	}
	if err := s.Exec(ctx,
		`CREATE worker_cursor SET id = $id, worker = 'memory_indexer', org_id = $org_id, last_sequence = 0;`,
		map[string]any{"id": "memory_indexer:" + fB.OrgID, "org_id": fB.OrgID}); err != nil {
		t.Fatalf("different org cursor insert failed: %v", err)
	}
}
