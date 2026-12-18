package retrieval

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestIndexMemoryBatchInsertsChunksAndVectors(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})
	memID := mustID(t, id.PrefixMemory)
	content := strings.Repeat("batchtopic alpha beta gamma delta ", 260)
	res, err := svc.IndexMemory(ctx, f.Actor, metaFor("batch_index"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "batch/key", 1, "hash_batch", content)
	if err != nil {
		t.Fatalf("IndexMemory: %v", err)
	}
	if len(res.Chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(res.Chunks))
	}
	if res.Embedded != len(res.Chunks) || res.Failed != 0 || res.Degraded {
		t.Fatalf("batch result counts = %+v", res)
	}
	chunkRows := requireRows(t, s,
		`SELECT record::id(id) AS id, chunk_index, embedding_status FROM memory_chunk WHERE memory_id = $id ORDER BY chunk_index ASC;`,
		map[string]any{"id": memID})
	if len(chunkRows) != len(res.Chunks) {
		t.Fatalf("stored chunks = %d, want %d", len(chunkRows), len(res.Chunks))
	}
	for i, row := range chunkRows {
		if intValueMust(t, row["chunk_index"]) != i || row["embedding_status"] != statusReady {
			t.Fatalf("chunk row %d = %#v", i, row)
		}
	}
	vectorRows := requireRows(t, s,
		`SELECT chunk_id, chunk_index, revision_seq FROM memory_chunk_vector WHERE memory_id = $id ORDER BY chunk_index ASC;`,
		map[string]any{"id": memID})
	if len(vectorRows) != len(res.Chunks) {
		t.Fatalf("stored vectors = %d, want %d", len(vectorRows), len(res.Chunks))
	}
	for i, row := range vectorRows {
		if stringValue(row["chunk_id"]) != res.Chunks[i].ID || intValueMust(t, row["chunk_index"]) != i {
			t.Fatalf("vector row %d = %#v, want chunk %s", i, row, res.Chunks[i].ID)
		}
	}
	// Re-indexing the same revision is idempotent (up-to-date fast path).
	again, err := svc.IndexMemory(ctx, f.Actor, metaFor("batch_replay"), f.OrgID, f.WorkspaceID, f.ProjectID, memID, "batch/key", 1, "hash_batch", content)
	if err != nil {
		t.Fatalf("replay IndexMemory: %v", err)
	}
	if len(again.Chunks) != len(res.Chunks) || again.RevisionHash != "hash_batch" {
		t.Fatalf("replay result = %+v", again)
	}
}

func intValueMust(t *testing.T, v any) int {
	t.Helper()
	n, ok := intValue(v)
	if !ok {
		t.Fatalf("not int: %T(%v)", v, v)
	}
	return n
}
