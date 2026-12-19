package retrieval

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestQueryEmbeddingCache(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	emb := &fakeEmbedder{}
	svc := New(s, events.NewWriter(), emb)

	memID := mustID(t, id.PrefixMemory)
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("cache_base"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "cache/base", 1, "hash_cache_base", "cachedtopic webhook retry content"); err != nil {
		t.Fatalf("index cache base: %v", err)
	}
	base := emb.calls.Load()

	searchVector := func(query string, explicit []float64) SearchResult {
		t.Helper()
		res, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
			OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
			Query: query, Mode: ModeVector, Limit: 5, QueryEmbedding: explicit,
		})
		if err != nil {
			t.Fatalf("vector search %q: %v", query, err)
		}
		return res
	}

	first := searchVector("cachedtopic", nil)
	if got := emb.calls.Load(); got != base+1 {
		t.Fatalf("embedder calls after first query = %d, want %d", got, base+1)
	}
	second := searchVector("cachedtopic", nil)
	if got := emb.calls.Load(); got != base+1 {
		t.Fatalf("embedder calls after cached repeat = %d, want %d", got, base+1)
	}
	if len(first.Hits) != len(second.Hits) {
		t.Fatalf("cached repeat changed hits: first=%+v second=%+v", first.Hits, second.Hits)
	}
	for i := range first.Hits {
		a, b := first.Hits[i], second.Hits[i]
		if a.ChunkID != b.ChunkID || a.Score != b.Score || a.Snippet != b.Snippet ||
			(a.VectorRank == nil) != (b.VectorRank == nil) ||
			(a.VectorRank != nil && *a.VectorRank != *b.VectorRank) {
			t.Fatalf("cached repeat hit[%d] = %+v, want %+v", i, b, a)
		}
	}

	searchVector("othertopic", nil)
	if got := emb.calls.Load(); got != base+2 {
		t.Fatalf("embedder calls after distinct query = %d, want %d", got, base+2)
	}

	explicit := explicitVector(VectorDimensions, map[int]float64{0: 1})
	searchVector("explicittopic", explicit)
	if got := emb.calls.Load(); got != base+2 {
		t.Fatalf("explicit query embedding called embedder: calls=%d want %d", got, base+2)
	}
	searchVector("explicittopic", nil)
	if got := emb.calls.Load(); got != base+3 {
		t.Fatalf("explicit query embedding was cached as automatic query: calls=%d want %d", got, base+3)
	}

	// A canceled context must not be served from the cache nor call the embedder.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	beforeCanceled := emb.calls.Load()
	if _, warning, ok := svc.resolveQueryEmbedding(canceled, SearchRequest{Query: "cachedtopic"}); ok || warning == "" {
		t.Fatalf("canceled resolveQueryEmbedding = ok:%v warning:%q, want degraded warning", ok, warning)
	}
	if got := emb.calls.Load(); got != beforeCanceled {
		t.Fatalf("canceled context called embedder: calls=%d want %d", got, beforeCanceled)
	}

	// Embedder errors must not be cached: a subsequent retry succeeds.
	failEmb := &fakeEmbedder{failErr: errors.New("provider down")}
	failSvc := New(s, events.NewWriter(), failEmb)
	failed, err := failSvc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "failuretopic", Mode: ModeVector, Limit: 5,
	})
	if err != nil {
		t.Fatalf("failing search returned error: %v", err)
	}
	if !failed.Degraded || len(failed.Warnings) == 0 {
		t.Fatalf("failing search = %+v, want degraded warning", failed)
	}
	if failEmb.calls.Load() != 1 {
		t.Fatalf("failing embedder calls = %d, want 1", failEmb.calls.Load())
	}
	failEmb.failErr = nil
	retried, err := failSvc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "failuretopic", Mode: ModeVector, Limit: 5,
	})
	if err != nil {
		t.Fatalf("retry search returned error: %v", err)
	}
	if retried.Degraded {
		t.Fatalf("retry search stayed degraded: %+v, warnings=%v", retried, retried.Warnings)
	}
	if failEmb.calls.Load() != 2 {
		t.Fatalf("retry embedder calls = %d, want 2 (error must not be cached)", failEmb.calls.Load())
	}
}

func TestQueryEmbeddingCacheBoundsAndTTL(t *testing.T) {
	var cache queryEmbeddingCache
	cache.capacity = 2
	cache.ttl = time.Minute
	now := time.Now()
	key := func(query string) queryEmbeddingCacheKey {
		return queryEmbeddingCacheKey{embedderType: "test", model: "m", dims: 1, query: query}
	}
	vec := func(v float64) []float64 { return []float64{v} }

	cache.put(key("a"), vec(1), now)
	cache.put(key("b"), vec(2), now)
	// Touch "a" so "b" becomes the least recently used entry.
	if got, ok := cache.get(key("a"), now); !ok || got[0] != 1 {
		t.Fatalf("cache get(a) = %v, %v", got, ok)
	}
	cache.put(key("c"), vec(3), now)
	if _, ok := cache.get(key("b"), now); ok {
		t.Fatalf("cache did not evict LRU entry b")
	}
	if got, ok := cache.get(key("c"), now); !ok || got[0] != 3 {
		t.Fatalf("cache get(c) = %v, %v", got, ok)
	}
	expired := now.Add(2 * time.Minute)
	if _, ok := cache.get(key("a"), expired); ok {
		t.Fatalf("cache returned expired entry")
	}
}

func TestAdaptiveFetchFillsHighLimitAcrossModes(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	// Two memories with ~88 chunks each produce identical-content duplicates
	// (memory dedupe plus mirror content dedupe) that outrank unique documents.
	duplicateContent := strings.Repeat("adaptiveterm ", 10000)
	for i := 0; i < 2; i++ {
		memID := mustID(t, id.PrefixMemory)
		key := fmt.Sprintf("dup/%d", i)
		if _, err := svc.IndexMemory(ctx, f.Actor, metaFor(fmt.Sprintf("dup%d", i)), f.OrgID, f.WorkspaceID, f.ProjectID,
			memID, key, 1, "hash_"+key, duplicateContent); err != nil {
			t.Fatalf("index duplicate %d: %v", i, err)
		}
	}
	for i := 0; i < 50; i++ {
		memID := mustID(t, id.PrefixMemory)
		key := fmt.Sprintf("unique/%02d", i)
		content := fmt.Sprintf("adaptiveterm uniquesource%02d distinct payload", i)
		if _, err := svc.IndexMemory(ctx, f.Actor, metaFor(fmt.Sprintf("uniq%d", i)), f.OrgID, f.WorkspaceID, f.ProjectID,
			memID, key, 1, "hash_"+key, content); err != nil {
			t.Fatalf("index unique %d: %v", i, err)
		}
	}
	totalChunks := countRows(t, s, "memory_chunk")
	if totalChunks <= 200 {
		t.Fatalf("test corpus needs more than 200 chunks to exercise adaptive expansion, got %d", totalChunks)
	}

	for _, mode := range []SearchMode{ModeLexical, ModeVector, ModeHybrid} {
		t.Run(string(mode), func(t *testing.T) {
			req := SearchRequest{
				OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
				Query: "adaptiveterm", Mode: mode, Limit: 50,
			}
			if mode != ModeLexical {
				req.QueryEmbedding = explicitVector(VectorDimensions, map[int]float64{0: 1})
			}
			res, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, req)
			if err != nil {
				t.Fatalf("%s search: %v", mode, err)
			}
			if res.Degraded {
				t.Fatalf("%s search degraded: warnings=%v", mode, res.Warnings)
			}
			if len(res.Hits) != 50 {
				t.Fatalf("%s hits = %d, want 50 (corpus has 52 unique memories)", mode, len(res.Hits))
			}
			seenChunks := make(map[string]struct{}, len(res.Hits))
			seenMemories := make(map[string]struct{}, len(res.Hits))
			for _, hit := range res.Hits {
				if _, dup := seenChunks[hit.ChunkID]; dup {
					t.Fatalf("%s duplicate chunk id %s", mode, hit.ChunkID)
				}
				seenChunks[hit.ChunkID] = struct{}{}
				if _, dup := seenMemories[hit.MemoryID]; dup {
					t.Fatalf("%s duplicate memory id %s", mode, hit.MemoryID)
				}
				seenMemories[hit.MemoryID] = struct{}{}
			}
		})
	}
}
