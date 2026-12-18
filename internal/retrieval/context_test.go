package retrieval

import (
	"math"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestBuildContextPackBudgetTruncationAndCitations(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	emb := &fakeEmbedder{}
	svc := New(s, events.NewWriter(), emb)

	docs := []struct {
		key     string
		content string
	}{
		{"ctx/one", "citationtopic alphatopic first document webhook retry"},
		{"ctx/two", "citationtopic betatopic second document token rotation"},
		{"ctx/three", "citationtopic third document lease fencing task claim"},
	}
	for i, doc := range docs {
		memID := mustID(t, id.PrefixMemory)
		if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("ctx"+string(rune('a'+i))), f.OrgID, f.WorkspaceID, f.ProjectID,
			memID, doc.key, 1, "hash_"+doc.key, doc.content); err != nil {
			t.Fatalf("index %s: %v", doc.key, err)
		}
	}

	req := SearchRequest{
		OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID,
		Query: "citationtopic", Mode: ModeLexical, Limit: 10,
	}
	search, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, req)
	if err != nil {
		t.Fatalf("search setup: %v", err)
	}
	if len(search.Hits) != 3 {
		t.Fatalf("search hits = %d, want 3: %+v", len(search.Hits), search.Hits)
	}
	costs := make([]int, len(search.Hits))
	for i, hit := range search.Hits {
		costs[i] = estimateTokens(hit.Snippet)
		if costs[i] <= 0 {
			t.Fatalf("hit %d snippet cost = %d", i, costs[i])
		}
	}

	twoBudget := costs[0] + costs[1]
	pack, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{
		MaxTokens:   twoBudget,
		MaxSnippets: 10,
	})
	if err != nil {
		t.Fatalf("BuildContextPack: %v", err)
	}
	if pack.Query != req.Query || pack.BudgetTokens != twoBudget || pack.UsedTokens != twoBudget ||
		pack.UsedTokens > pack.BudgetTokens {
		t.Fatalf("unexpected pack budget fields: %+v", pack)
	}
	if len(pack.Citations) != 2 || pack.Omitted != 1 || !pack.Truncated {
		t.Fatalf("unexpected pack truncation fields: %+v", pack)
	}
	if pack.Degraded || len(pack.Warnings) != 0 {
		t.Fatalf("unexpected pack degraded fields: %+v", pack)
	}
	for i, citation := range pack.Citations {
		hit := search.Hits[i]
		if citation.ChunkID != hit.ChunkID || citation.MemoryID != hit.MemoryID ||
			citation.MemoryKey != hit.MemoryKey || citation.RevisionSeq != hit.RevisionSeq ||
			citation.RevisionHash != hit.RevisionHash || citation.ChunkIndex != hit.ChunkIndex ||
			citation.Text != hit.Text || citation.Snippet != hit.Snippet ||
			math.Abs(citation.Score-hit.Score) > 1e-12 {
			t.Fatalf("citation[%d] = %+v, want hit %+v", i, citation, hit)
		}
		if citation.RevisionHash != "hash_"+citation.MemoryKey {
			t.Fatalf("citation[%d] revision hash mismatch: %+v", i, citation)
		}
	}

	snippetOnly, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{
		MaxTokens:   1000,
		MaxSnippets: 1,
	})
	if err != nil {
		t.Fatalf("BuildContextPack max snippets: %v", err)
	}
	if len(snippetOnly.Citations) != 1 || snippetOnly.Omitted != 2 || !snippetOnly.Truncated ||
		snippetOnly.UsedTokens != costs[0] {
		t.Fatalf("unexpected max snippets pack: %+v", snippetOnly)
	}

	tiny, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{
		MaxTokens:   1,
		MaxSnippets: 10,
	})
	if err != nil {
		t.Fatalf("BuildContextPack tiny: %v", err)
	}
	if tiny.Citations == nil || len(tiny.Citations) != 0 || tiny.UsedTokens != 0 ||
		tiny.Omitted != 3 || !tiny.Truncated || tiny.UsedTokens > tiny.BudgetTokens {
		t.Fatalf("unexpected tiny budget pack: %+v", tiny)
	}

	noMatchReq := req
	noMatchReq.Query = "nomatchtermxyz"
	empty, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, noMatchReq, ContextBudget{
		MaxTokens:   50,
		MaxSnippets: 5,
	})
	if err != nil {
		t.Fatalf("BuildContextPack no match: %v", err)
	}
	if empty.Citations == nil || len(empty.Citations) != 0 || empty.Omitted != 0 ||
		empty.Truncated || empty.UsedTokens != 0 || empty.BudgetTokens != 50 {
		t.Fatalf("unexpected empty pack: %+v", empty)
	}

	defaults, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{})
	if err != nil {
		t.Fatalf("BuildContextPack defaults: %v", err)
	}
	if defaults.BudgetTokens != defaultContextMaxTokens || len(defaults.Citations) != 3 ||
		defaults.Omitted != 0 || defaults.Truncated || defaults.UsedTokens > defaults.BudgetTokens {
		t.Fatalf("unexpected default budget pack: %+v", defaults)
	}
	wantUsed := costs[0] + costs[1] + costs[2]
	if defaults.UsedTokens != wantUsed {
		t.Fatalf("default used tokens = %d, want %d", defaults.UsedTokens, wantUsed)
	}

	if _, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{MaxTokens: -1}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("negative max tokens error = %v, want invalid", err)
	}
	if _, err := svc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, req, ContextBudget{MaxSnippets: -1}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("negative max snippets error = %v, want invalid", err)
	}

	// Degraded hybrid search preserves warnings and falls back to lexical
	// citations.
	noEmbedSvc := New(s, events.NewWriter(), nil)
	hybReq := req
	hybReq.Mode = ModeHybrid
	degradedPack, err := noEmbedSvc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, hybReq, ContextBudget{
		MaxTokens:   1000,
		MaxSnippets: 10,
	})
	if err != nil {
		t.Fatalf("BuildContextPack degraded hybrid: %v", err)
	}
	if !degradedPack.Degraded || len(degradedPack.Warnings) == 0 ||
		len(degradedPack.Citations) != 3 || degradedPack.Omitted != 0 || degradedPack.Truncated {
		t.Fatalf("unexpected degraded pack: %+v", degradedPack)
	}
	vecReq := req
	vecReq.Mode = ModeVector
	vecPack, err := noEmbedSvc.BuildContextPack(ctx, f.Actor, f.OrgID, f.ProjectID, vecReq, ContextBudget{
		MaxTokens:   1000,
		MaxSnippets: 10,
	})
	if err != nil {
		t.Fatalf("BuildContextPack degraded vector: %v", err)
	}
	if !vecPack.Degraded || len(vecPack.Warnings) == 0 ||
		vecPack.Citations == nil || len(vecPack.Citations) != 0 ||
		vecPack.Omitted != 0 || vecPack.Truncated {
		t.Fatalf("unexpected degraded vector pack: %+v", vecPack)
	}
}
