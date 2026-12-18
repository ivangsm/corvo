package retrieval

import (
	"math"
	"sort"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestHybridWeightedRRFRankingIntegration(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	docs := []struct {
		key     string
		content string
	}{
		{"rank/a", "shared alpha token retry"},
		{"rank/b", "shared beta gamma delta"},
		{"rank/c", "token rotation jwt signature"},
		{"rank/d", "shared token rotation delta"},
	}
	for i, doc := range docs {
		memID := mustID(t, id.PrefixMemory)
		if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("rank"+string(rune('a'+i))), f.OrgID, f.WorkspaceID, f.ProjectID,
			memID, doc.key, 1, "hash_"+doc.key, doc.content); err != nil {
			t.Fatalf("index %s: %v", doc.key, err)
		}
	}

	q := SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query:          "shared",
		QueryEmbedding: explicitVector(VectorDimensions, map[int]float64{4: 1}),
		Limit:          10,
	}
	lexReq := q
	lexReq.Mode = ModeLexical
	lexical, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, lexReq)
	if err != nil {
		t.Fatalf("lexical search: %v", err)
	}
	if len(lexical.Hits) != 3 {
		t.Fatalf("lexical hits = %d, want 3: %+v", len(lexical.Hits), lexical.Hits)
	}
	for _, hit := range lexical.Hits {
		if hit.MemoryKey == "rank/c" {
			t.Fatalf("lexical search matched non-matching key: %+v", hit)
		}
		if hit.LexicalRank == nil || hit.VectorRank != nil {
			t.Fatalf("lexical hit ranks unexpected: %+v", hit)
		}
	}

	vecReq := q
	vecReq.Mode = ModeVector
	vector, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, vecReq)
	if err != nil {
		t.Fatalf("vector search: %v", err)
	}
	if len(vector.Hits) != len(docs) {
		t.Fatalf("vector hits = %d, want %d", len(vector.Hits), len(docs))
	}
	var vectorOnlyKey string
	for _, hit := range vector.Hits {
		if hit.LexicalRank != nil || hit.VectorRank == nil {
			t.Fatalf("vector hit ranks unexpected: %+v", hit)
		}
		if hit.MemoryKey == "rank/c" {
			vectorOnlyKey = "rank/c"
		}
	}
	if vectorOnlyKey == "" {
		t.Fatalf("vector search did not include rank/c: %+v", vector.Hits)
	}

	hybReq := q
	hybReq.Mode = ModeHybrid
	hybrid, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, hybReq)
	if err != nil {
		t.Fatalf("hybrid search: %v", err)
	}
	if hybrid.Degraded || hybrid.Mode != ModeHybrid || len(hybrid.Hits) != len(docs) {
		t.Fatalf("hybrid result = %+v", hybrid)
	}

	type expectedEntry struct {
		hit     SearchHit
		score   float64
		lexRank *int
		vecRank *int
	}
	expected := make(map[string]*expectedEntry)
	for i, hit := range lexical.Hits {
		rank := i + 1
		if hit.LexicalRank != nil {
			rank = *hit.LexicalRank
		}
		r := rank
		expected[hit.ChunkID] = &expectedEntry{
			hit:     hit,
			score:   0.35 / (60 + float64(rank)),
			lexRank: &r,
		}
	}
	for i, hit := range vector.Hits {
		rank := i + 1
		if hit.VectorRank != nil {
			rank = *hit.VectorRank
		}
		r := rank
		entry, ok := expected[hit.ChunkID]
		if !ok {
			entry = &expectedEntry{hit: hit}
			expected[hit.ChunkID] = entry
		}
		entry.vecRank = &r
		entry.score += 0.65 / (60 + float64(rank))
	}
	expectedOrder := make([]*expectedEntry, 0, len(expected))
	for _, entry := range expected {
		expectedOrder = append(expectedOrder, entry)
	}
	sort.SliceStable(expectedOrder, func(i, j int) bool {
		if expectedOrder[i].score != expectedOrder[j].score {
			return expectedOrder[i].score > expectedOrder[j].score
		}
		return expectedOrder[i].hit.ChunkID < expectedOrder[j].hit.ChunkID
	})
	seen := make(map[string]struct{}, len(hybrid.Hits))
	for i, hit := range hybrid.Hits {
		if _, dup := seen[hit.ChunkID]; dup {
			t.Fatalf("duplicate hybrid hit %s", hit.ChunkID)
		}
		seen[hit.ChunkID] = struct{}{}
		want := expectedOrder[i]
		if hit.ChunkID != want.hit.ChunkID {
			for hi, h := range hybrid.Hits {
				t.Logf("hybrid[%d] id=%s key=%s score=%v lex=%v vec=%v", hi, h.ChunkID, h.MemoryKey, h.Score, h.LexicalRank, h.VectorRank)
			}
			for ei, e := range expectedOrder {
				t.Logf("expect[%d] id=%s key=%s score=%v lex=%v vec=%v", ei, e.hit.ChunkID, e.hit.MemoryKey, e.score, e.lexRank, e.vecRank)
			}
			t.Fatalf("hybrid hit[%d] = %s, want %s", i, hit.ChunkID, want.hit.ChunkID)
		}
		if math.Abs(hit.Score-want.score) > 1e-12 {
			for hi, h := range hybrid.Hits {
				t.Logf("hybrid[%d] id=%s key=%s score=%v lex=%v vec=%v", hi, h.ChunkID, h.MemoryKey, h.Score, h.LexicalRank, h.VectorRank)
			}
			for ei, e := range expectedOrder {
				t.Logf("expect[%d] id=%s key=%s score=%v lex=%v vec=%v", ei, e.hit.ChunkID, e.hit.MemoryKey, e.score, e.lexRank, e.vecRank)
			}
			for vi, v := range vector.Hits {
				t.Logf("vector[%d] id=%s key=%s score=%v vec=%v", vi, v.ChunkID, v.MemoryKey, v.Score, v.VectorRank)
			}
			t.Fatalf("hybrid hit[%d] score = %v, want %v", i, hit.Score, want.score)
		}
		if (hit.LexicalRank == nil) != (want.lexRank == nil) ||
			(hit.LexicalRank != nil && *hit.LexicalRank != *want.lexRank) ||
			(hit.VectorRank == nil) != (want.vecRank == nil) ||
			(hit.VectorRank != nil && *hit.VectorRank != *want.vecRank) {
			t.Fatalf("hybrid hit[%d] ranks = %v/%v, want %v/%v", i, hit.LexicalRank, hit.VectorRank, want.lexRank, want.vecRank)
		}
		if hit.Snippet == "" || hit.RevisionHash != "hash_"+hit.MemoryKey {
			t.Fatalf("hybrid hit[%d] metadata = %+v", i, hit)
		}
	}

	// Hybrid applies the requested limit after fusion.
	hybReq.Limit = 2
	limited, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, hybReq)
	if err != nil {
		t.Fatalf("limited hybrid search: %v", err)
	}
	if len(limited.Hits) != 2 || limited.Hits[0].ChunkID != hybrid.Hits[0].ChunkID || limited.Hits[1].ChunkID != hybrid.Hits[1].ChunkID {
		t.Fatalf("limited hybrid hits = %+v", limited.Hits)
	}
}

func TestSearchScopeIsolation(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	fA := seedTenant(t, s)
	fB := seedTenant(t, s)
	projA2 := addProject(t, s, fA.OrgID, fA.WorkspaceID, "Second")
	wsA2 := addWorkspace(t, s, fA.OrgID, "Other")
	projAws2 := addProject(t, s, fA.OrgID, wsA2, "OtherWS")
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	type indexedDoc struct {
		scopeWorkspace string
		scopeProject   string
		actor          events.Actor
		memID          string
		key            string
		content        string
	}
	docs := []indexedDoc{
		{fA.WorkspaceID, fA.ProjectID, fA.Actor, mustID(t, id.PrefixMemory), "scope/a", "sharedterm webhook retry unicodescopea"},
		{fA.WorkspaceID, projA2, fA.Actor, mustID(t, id.PrefixMemory), "scope/a2", "sharedterm webhook retry unicodescopea2"},
		{wsA2, projAws2, fA.Actor, mustID(t, id.PrefixMemory), "scope/aws", "sharedterm webhook retry unicodescopeaws"},
		{fB.WorkspaceID, fB.ProjectID, fB.Actor, mustID(t, id.PrefixMemory), "scope/b", "sharedterm webhook retry unicodescopeb"},
	}
	for i, doc := range docs {
		orgID := fA.OrgID
		if doc.actor.OrgID == fB.OrgID {
			orgID = fB.OrgID
		}
		if _, err := svc.IndexMemory(ctx, doc.actor, metaFor("scope"+string(rune('a'+i))), orgID, doc.scopeWorkspace,
			doc.scopeProject, doc.memID, doc.key, 1, "hash_"+doc.key, doc.content); err != nil {
			t.Fatalf("index %s: %v", doc.key, err)
		}
	}
	if countRows(t, s, "memory_chunk") != 4 || countRows(t, s, "memory_chunk_vector") != 4 {
		t.Fatalf("unexpected total rows chunk=%d vector=%d", countRows(t, s, "memory_chunk"), countRows(t, s, "memory_chunk_vector"))
	}

	checkOnly := func(label string, result SearchResult, wantKey string) {
		t.Helper()
		if result.Hits == nil || len(result.Hits) != 1 {
			t.Fatalf("%s hits = %+v, want exactly %s", label, result.Hits, wantKey)
		}
		if result.Hits[0].MemoryKey != wantKey {
			t.Fatalf("%s leaked hit key %q, want %q", label, result.Hits[0].MemoryKey, wantKey)
		}
	}

	// Lexical, vector, and hybrid searches from project A only see project A.
	for _, mode := range []SearchMode{ModeLexical, ModeVector, ModeHybrid} {
		req := SearchRequest{
			OrgID: fA.OrgID, WorkspaceID: fA.WorkspaceID, ProjectID: fA.ProjectID,
			Query: "sharedterm", Mode: mode,
		}
		if mode != ModeLexical {
			req.QueryEmbedding = explicitVector(VectorDimensions, map[int]float64{0: 1, 1: 1})
		}
		res, err := svc.Search(ctx, fA.Actor, fA.OrgID, fA.ProjectID, req)
		if err != nil {
			t.Fatalf("%s search project A: %v", mode, err)
		}
		checkOnly(string(mode)+" projectA", res, "scope/a")
	}

	// Same-org sibling projects remain isolated and workspace-scoped projects
	// never leak into each other.
	resA2, err := svc.Search(ctx, fA.Actor, fA.OrgID, projA2, SearchRequest{
		OrgID: fA.OrgID, WorkspaceID: fA.WorkspaceID, ProjectID: projA2, Query: "sharedterm", Mode: ModeHybrid,
	})
	if err != nil {
		t.Fatalf("search project A2: %v", err)
	}
	checkOnly("projectA2", resA2, "scope/a2")
	resAws, err := svc.Search(ctx, fA.Actor, fA.OrgID, projAws2, SearchRequest{
		WorkspaceID: wsA2, ProjectID: projAws2, Query: "sharedterm", Mode: ModeHybrid,
	})
	if err != nil {
		t.Fatalf("search project Aws2: %v", err)
	}
	checkOnly("projectAws2", resAws, "scope/aws")

	// Other organization's project is invisible to org A.
	resB, err := svc.Search(ctx, fB.Actor, fB.OrgID, fB.ProjectID, SearchRequest{Query: "sharedterm", Mode: ModeHybrid})
	if err != nil {
		t.Fatalf("search project B: %v", err)
	}
	checkOnly("projectB", resB, "scope/b")
	if _, err := svc.Search(ctx, fA.Actor, fA.OrgID, fB.ProjectID, SearchRequest{Query: "sharedterm", Mode: ModeLexical}); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project search error = %v, want not found", err)
	}
	if _, err := svc.Search(ctx, fB.Actor, fA.OrgID, fA.ProjectID, SearchRequest{Query: "sharedterm", Mode: ModeLexical}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor search error = %v, want forbidden", err)
	}
	if _, err := svc.Search(ctx, fA.Actor, fA.OrgID, fA.ProjectID, SearchRequest{Query: "sharedterm", Mode: ModeLexical, WorkspaceID: wsA2}); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("workspace mismatch search error = %v, want not found", err)
	}
	if _, err := svc.IndexMemory(ctx, fA.Actor, metaFor("wrong_ws_index"), fA.OrgID, wsA2, fA.ProjectID, mustID(t, id.PrefixMemory),
		"scope/wrong", 1, "hash_wrong", "sharedterm content"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("workspace mismatch index error = %v, want not found", err)
	}
}
