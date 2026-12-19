package retrieval

import (
	"errors"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestIndexMemoryRejectsStaleAndArchivedRevision(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	memID := mustID(t, id.PrefixMemory)
	requireExec(t, s, `CREATE memory_entry SET
		id = $id, org_id = $org_id, workspace_id = $workspace_id, project_id = $project_id,
		key = 'docs/guard', content = 'archivetopic webhook retry', digest = 'd',
		head_hash = 'hash1', revision = 1, archived = false,
		created_by = 'prn_test', updated_by = 'prn_test';`,
		map[string]any{"id": memID, "org_id": f.OrgID, "workspace_id": f.WorkspaceID, "project_id": f.ProjectID})
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("guard1"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "docs/guard", 1, "hash1", "archivetopic webhook retry"); err != nil {
		t.Fatalf("index rev1: %v", err)
	}

	requireExec(t, s, `UPDATE memory_entry SET revision = 2, head_hash = 'hash2' WHERE record::id(id) = $id;`,
		map[string]any{"id": memID})
	_, err := svc.IndexMemory(ctx, f.Actor, metaFor("guard_stale"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "docs/guard", 1, "hash1", "staletopic webhook retry")
	if !apperr.IsCode(err, apperr.CodeConflict) || !errors.Is(err, ErrIndexStale) {
		t.Fatalf("stale IndexMemory error = %v, want conflict ErrIndexStale", err)
	}
	rows := requireRows(t, s, `SELECT revision_hash FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(rows) != 1 || rows[0]["revision_hash"] != "hash1" {
		t.Fatalf("stale index mutated chunks: %#v", rows)
	}

	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("guard2"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "docs/guard", 2, "hash2", "archivetopic webhook retry updated"); err != nil {
		t.Fatalf("index rev2: %v", err)
	}
	requireExec(t, s, `UPDATE memory_entry SET archived = true WHERE record::id(id) = $id;`, map[string]any{"id": memID})
	_, err = svc.IndexMemory(ctx, f.Actor, metaFor("guard_archived"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "docs/guard", 2, "hash2", "archivetopic webhook retry updated")
	if !apperr.IsCode(err, apperr.CodeConflict) || !errors.Is(err, ErrIndexArchived) {
		t.Fatalf("archived IndexMemory error = %v, want conflict ErrIndexArchived", err)
	}
	rows = requireRows(t, s, `SELECT revision_hash FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID})
	if len(rows) != 1 || rows[0]["revision_hash"] != "hash2" {
		t.Fatalf("archived index mutated chunks: %#v", rows)
	}

	// Even without synchronous purge, archived memories must be hidden from
	// lexical, vector, and hybrid search immediately.
	for _, mode := range []SearchMode{ModeLexical, ModeVector, ModeHybrid} {
		req := SearchRequest{OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
			Query: "archivetopic", Mode: mode}
		if mode != ModeLexical {
			req.QueryEmbedding = explicitVector(VectorDimensions, map[int]float64{0: 1})
		}
		res, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, req)
		if err != nil {
			t.Fatalf("%s search archived: %v", mode, err)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("%s search leaked archived hit: %+v", mode, res.Hits)
		}
	}
}

func TestBuildContextPackChargesReturnedTextTokens(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	content := strings.Repeat("filler ", 100) + "budgettopic " + strings.Repeat("tail ", 100)
	memID := mustID(t, id.PrefixMemory)
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("budget_real"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "ctx/budget", 1, "hash_budget", content); err != nil {
		t.Fatalf("index: %v", err)
	}
	req := SearchRequest{OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "budgettopic", Mode: ModeLexical, Limit: 5}
	search, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, req)
	if err != nil || len(search.Hits) != 1 {
		t.Fatalf("search = %+v err=%v", search, err)
	}
	snippetCost := estimateTokens(search.Hits[0].Snippet)
	if estimateTokens(search.Hits[0].Text) <= snippetCost {
		t.Fatalf("test content too short for snippet/text difference: text=%d snippet=%d",
			estimateTokens(search.Hits[0].Text), snippetCost)
	}
	budget := snippetCost + 1
	pack, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{
		MaxTokens:   budget,
		MaxSnippets: 5,
	})
	if err != nil {
		t.Fatalf("BuildContextPack: %v", err)
	}
	if len(pack.Citations) != 1 {
		t.Fatalf("citations = %#v, want 1 within snippet budget %d", pack.Citations, budget)
	}
	total := 0
	for _, citation := range pack.Citations {
		total += estimateTokens(citation.Snippet)
		if citation.Text != "" || len([]rune(citation.Snippet)) > maxSnippetRunes {
			t.Fatalf("citation must not duplicate full text and must be a budgeted snippet: %+v", citation)
		}
	}
	if total != pack.UsedTokens || pack.UsedTokens > pack.BudgetTokens || pack.UsedTokens > budget {
		t.Fatalf("real token sum=%d used=%d budget=%d", total, pack.UsedTokens, pack.BudgetTokens)
	}
}

func TestVectorSearchMultiTenantRecall(t *testing.T) {
	s := newTestStore(t, 6)
	ctx := testContext(t)
	fA := seedTenant(t, s)
	fB := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	for i := 0; i < 20; i++ {
		memID := mustID(t, id.PrefixMemory)
		if _, err := svc.IndexMemory(ctx, fA.Actor, metaFor("tenantA"+string(rune('a'+i%26))),
			fA.OrgID, fA.WorkspaceID, fA.ProjectID, memID, "tenant/a",
			1, "hash_a", "webhook uniqueterma alpha"); err != nil {
			t.Fatalf("index tenant A %d: %v", i, err)
		}
	}
	var bIDs []string
	for i := 0; i < 2; i++ {
		memID := mustID(t, id.PrefixMemory)
		bIDs = append(bIDs, memID)
		if _, err := svc.IndexMemory(ctx, fB.Actor, metaFor("tenantB"+string(rune('a'+i))),
			fB.OrgID, fB.WorkspaceID, fB.ProjectID, memID, "tenant/b",
			1, "hash_b", "retry uniquetermb beta"); err != nil {
			t.Fatalf("index tenant B %d: %v", i, err)
		}
	}

	res, err := svc.Search(ctx, fB.Actor, fB.OrgID, fB.ProjectID, SearchRequest{
		OrgID:          fB.OrgID,
		WorkspaceID:    fB.WorkspaceID,
		ProjectID:      fB.ProjectID,
		Query:          "retry",
		Mode:           ModeVector,
		Limit:          2,
		QueryEmbedding: explicitVector(VectorDimensions, map[int]float64{0: 1}),
	})
	if err != nil {
		t.Fatalf("vector search tenant B: %v", err)
	}
	if len(res.Hits) != 2 {
		t.Fatalf("tenant B vector hits = %d, want 2: %+v", len(res.Hits), res.Hits)
	}
	seen := map[string]bool{}
	for _, hit := range res.Hits {
		if hit.MemoryID != bIDs[0] && hit.MemoryID != bIDs[1] {
			t.Fatalf("tenant B vector search leaked cross-tenant hit: %+v", hit)
		}
		seen[hit.MemoryID] = true
	}
	if len(seen) != 2 {
		t.Fatalf("tenant B hits did not include both tenant memories: %+v", res.Hits)
	}
}
