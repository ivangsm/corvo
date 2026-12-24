package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
)

func TestMemoryGraphRetrievalAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Memory Alpha")
	base := "/v1/projects/" + fx.Project.ID

	t.Run("auth required", func(t *testing.T) {
		rec := env.do(http.MethodGet, base+"/memories", nil, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("empty manifest is non-null", func(t *testing.T) {
		rec := env.doWithToken(http.MethodGet, base+"/memories", fx.Token, nil)
		assertStatus(t, rec, http.StatusOK)
		resp := decodeBody[struct {
			Memories []memory.ManifestEntry `json:"memories"`
		}](t, rec)
		if resp.Memories == nil || len(resp.Memories) != 0 {
			t.Fatalf("memories = %#v, want non-nil empty", resp.Memories)
		}
		if !strings.Contains(rec.Body.String(), `"memories":[]`) {
			t.Fatalf("empty manifest body = %s", rec.Body.String())
		}
	})

	key := "runbook/deploy"
	var created memory.StoreResult
	t.Run("create read history and stale update", func(t *testing.T) {
		rec := env.do(http.MethodPost, base+"/memories", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-memory-create",
		}, map[string]any{
			"key":       key,
			"content":   "Deploy canary releases for payments service.",
			"rationale": "Initial runbook",
		})
		created = decodeBodyAt[memory.StoreResult](t, rec, http.StatusCreated)
		if !created.Created || created.Memory.Key != key || created.Memory.ProjectID != fx.Project.ID ||
			created.Memory.WorkspaceID != fx.Workspace.ID || created.Memory.OrgID != fx.Org.ID ||
			created.Revision.Seq != 1 || created.Revision.AuthorPrincipalID != fx.Owner.ID ||
			created.Revision.AuthorKind != "human" || created.Memory.Digest == "" {
			t.Fatalf("unexpected store result: %+v", created)
		}
		if ids := env.auditRequestIDs("memory.store"); !containsString(ids, "req-memory-create") {
			t.Fatalf("memory.store audit request ids = %v, want req-memory-create", ids)
		}

		getRec := env.doWithToken(http.MethodGet, base+"/memories/by-key?key="+key, fx.Token, nil)
		got := decodeBodyAt[memory.Memory](t, getRec, http.StatusOK)
		if got.ID != created.Memory.ID || got.HeadHash != created.Memory.HeadHash || got.Content != created.Memory.Content {
			t.Fatalf("Get memory = %+v, want %+v", got, created.Memory)
		}

		histRec := env.doWithToken(http.MethodGet, base+"/memories/history?key="+key, fx.Token, nil)
		hist := decodeBodyAt[struct {
			Revisions []memory.Revision `json:"revisions"`
		}](t, histRec, http.StatusOK)
		if len(hist.Revisions) != 1 || hist.Revisions[0].Hash != created.Memory.HeadHash {
			t.Fatalf("history = %+v", hist.Revisions)
		}

		manifestRec := env.doWithToken(http.MethodGet, base+"/memories", fx.Token, nil)
		manifest := decodeBodyAt[struct {
			Memories []memory.ManifestEntry `json:"memories"`
		}](t, manifestRec, http.StatusOK)
		if len(manifest.Memories) != 1 || manifest.Memories[0].Key != key ||
			manifest.Memories[0].Revision != 1 {
			t.Fatalf("manifest = %+v", manifest.Memories)
		}

		staleRec := env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
			"key":                  key,
			"content":              "Deploy blue-green releases for payments service.",
			"rationale":            "Update runbook",
			"expected_parent_hash": "deadbeef",
		})
		staleErr := assertError(t, staleRec, http.StatusConflict, "stale_revision", "")
		diff, _ := staleErr.Details["diff"].(string)
		if !strings.Contains(diff, "canary") || !strings.Contains(diff, "blue-green") {
			t.Fatalf("stale details diff = %q; details=%v", diff, staleErr.Details)
		}
		if staleErr.Details["current_hash"] != created.Memory.HeadHash ||
			staleErr.Details["current_content"] != created.Memory.Content {
			t.Fatalf("stale details missing current head: %v", staleErr.Details)
		}

		updateRec := env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
			"key":                  key,
			"content":              "Deploy blue-green releases for payments service.",
			"rationale":            "Update runbook",
			"expected_parent_hash": created.Memory.HeadHash,
		})
		updated := decodeBodyAt[memory.StoreResult](t, updateRec, http.StatusOK)
		if updated.Created || updated.Memory.Revision != 2 || updated.Memory.HeadHash == created.Memory.HeadHash {
			t.Fatalf("updated result = %+v", updated)
		}
		created = updated

		histRec = env.doWithToken(http.MethodGet, base+"/memories/history?key="+key, fx.Token, nil)
		hist = decodeBodyAt[struct {
			Revisions []memory.Revision `json:"revisions"`
		}](t, histRec, http.StatusOK)
		if len(hist.Revisions) != 2 || hist.Revisions[1].Hash != updated.Memory.HeadHash {
			t.Fatalf("history after update = %+v", hist.Revisions)
		}
	})

	t.Run("archive and restore", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, base+"/memories/archive", fx.Token, map[string]any{
			"key":    key,
			"reason": "temporarily obsolete",
		})
		archived := decodeBodyAt[memory.Memory](t, rec, http.StatusOK)
		if !archived.Archived {
			t.Fatalf("archive result not archived: %+v", archived)
		}
		manifestRec := env.doWithToken(http.MethodGet, base+"/memories", fx.Token, nil)
		manifest := decodeBodyAt[struct {
			Memories []memory.ManifestEntry `json:"memories"`
		}](t, manifestRec, http.StatusOK)
		if len(manifest.Memories) != 0 {
			t.Fatalf("manifest includes archived key: %+v", manifest.Memories)
		}
		// Archived entries remain readable by key.
		getRec := env.doWithToken(http.MethodGet, base+"/memories/by-key?key="+key, fx.Token, nil)
		got := decodeBodyAt[memory.Memory](t, getRec, http.StatusOK)
		if !got.Archived {
			t.Fatalf("by-key archived flag = false")
		}

		restoreRec := env.doWithToken(http.MethodPost, base+"/memories/restore", fx.Token, map[string]any{"key": key})
		restored := decodeBodyAt[memory.Memory](t, restoreRec, http.StatusOK)
		if restored.Archived {
			t.Fatalf("restore result still archived: %+v", restored)
		}
		manifestRec = env.doWithToken(http.MethodGet, base+"/memories", fx.Token, nil)
		manifest = decodeBodyAt[struct {
			Memories []memory.ManifestEntry `json:"memories"`
		}](t, manifestRec, http.StatusOK)
		if len(manifest.Memories) != 1 || manifest.Memories[0].Key != key {
			t.Fatalf("manifest after restore = %+v", manifest.Memories)
		}

		// Archive validation.
		bad := env.doWithToken(http.MethodPost, base+"/memories/archive", fx.Token, map[string]any{"key": key, "reason": "  "})
		assertError(t, bad, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("index search and context pack", func(t *testing.T) {
		indexRec := env.doWithToken(http.MethodPost, base+"/memories/index", fx.Token, map[string]any{"key": key})
		indexed := decodeBodyAt[retrieval.IndexResult](t, indexRec, http.StatusOK)
		if indexed.MemoryID != created.Memory.ID || indexed.MemoryKey != key || indexed.RevisionSeq != 2 ||
			len(indexed.Chunks) == 0 || !indexed.Degraded {
			t.Fatalf("index result = %+v", indexed)
		}

		searchRec := env.doWithToken(http.MethodPost, base+"/search", fx.Token, map[string]any{
			"query": "blue-green",
			"mode":  "lexical",
		})
		search := decodeBodyAt[retrieval.SearchResult](t, searchRec, http.StatusOK)
		if len(search.Hits) == 0 || search.Hits[0].MemoryKey != key ||
			search.Mode != retrieval.ModeLexical {
			t.Fatalf("search result = %+v", search)
		}

		defaultRec := env.doWithToken(http.MethodPost, base+"/search", fx.Token, map[string]any{
			"query": "blue-green",
		})
		defaultRes := decodeBodyAt[retrieval.SearchResult](t, defaultRec, http.StatusOK)
		if len(defaultRes.Hits) == 0 || defaultRes.Mode != retrieval.ModeLexical || defaultRes.Degraded || len(defaultRes.Warnings) != 0 {
			t.Fatalf("omitted mode without embedder should default cleanly to lexical: %+v", defaultRes)
		}

		hybridRec := env.doWithToken(http.MethodPost, base+"/search", fx.Token, map[string]any{
			"query": "blue-green",
			"mode":  "hybrid",
		})
		hybrid := decodeBodyAt[retrieval.SearchResult](t, hybridRec, http.StatusOK)
		if len(hybrid.Hits) == 0 || !hybrid.Degraded || len(hybrid.Warnings) == 0 {
			t.Fatalf("explicit hybrid without embedder should degrade to lexical: %+v", hybrid)
		}

		ctxRec := env.doWithToken(http.MethodPost, base+"/context", fx.Token, map[string]any{
			"query":         "blue-green",
			"mode":          "lexical",
			"budget_tokens": 500,
			"max_snippets":  1,
		})
		pack := decodeBodyAt[retrieval.ContextPack](t, ctxRec, http.StatusOK)
		if len(pack.Citations) != 1 || pack.BudgetTokens != 500 || pack.UsedTokens > 500 ||
			pack.Citations[0].MemoryKey != key {
			t.Fatalf("context pack = %+v", pack)
		}

		for _, body := range []map[string]any{
			{"query": "blue-green", "budget_tokens": -1},
			{"query": "blue-green", "max_snippets": -1},
			{"query": "blue-green", "mode": "semantic"},
			{"query": "blue-green", "limit": -2},
		} {
			rec := env.doWithToken(http.MethodPost, base+"/context", fx.Token, body)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		}
		badSearch := env.doWithToken(http.MethodPost, base+"/search", fx.Token, map[string]any{
			"query":           "blue-green",
			"query_embedding": []float64{1, 2, 3},
		})
		assertError(t, badSearch, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("graph edges traverse and retire", func(t *testing.T) {
		badEdge := env.doWithToken(http.MethodPost, base+"/graph/edges", fx.Token, map[string]any{
			"from":     map[string]any{"kind": "memory", "ref": key},
			"to":       map[string]any{"kind": "artifact", "ref": "adr-1"},
			"relation": "supports",
			"evidence": "   ",
			"source":   "test",
		})
		assertError(t, badEdge, http.StatusBadRequest, "invalid_argument", "")

		edgeRec := env.doWithToken(http.MethodPost, base+"/graph/edges", fx.Token, map[string]any{
			"from":     map[string]any{"kind": "memory", "ref": key},
			"to":       map[string]any{"kind": "artifact", "ref": "adr-1"},
			"relation": "supports",
			"evidence": "ADR-1 describes canary rollout evidence",
			"source":   "api-test",
		})
		edge := decodeBodyAt[memory.Edge](t, edgeRec, http.StatusCreated)
		if !edge.Active || edge.Relation != "supports" || edge.Evidence == "" ||
			edge.ProjectID != fx.Project.ID || edge.Source != "api-test" {
			t.Fatalf("edge = %+v", edge)
		}

		traverseRec := env.doWithToken(http.MethodGet,
			base+"/graph/traverse?kind=memory&ref="+key+"&depth=1&direction=out&relations=supports", fx.Token, nil)
		graph := decodeBodyAt[memory.GraphResult](t, traverseRec, http.StatusOK)
		if len(graph.Edges) != 1 || graph.Edges[0].ID != edge.ID ||
			len(graph.Nodes) != 1 || graph.Nodes[0].Ref != "adr-1" || graph.Nodes[0].Kind != "artifact" {
			t.Fatalf("graph traversal = %+v", graph)
		}

		deleteRec := env.doWithToken(http.MethodDelete, base+"/graph/edges/"+edge.ID, fx.Token, nil)
		assertStatus(t, deleteRec, http.StatusNoContent)
		if deleteRec.Body.Len() != 0 {
			t.Fatalf("delete edge body = %q, want empty", deleteRec.Body.String())
		}

		traverseRec = env.doWithToken(http.MethodGet,
			base+"/graph/traverse?kind=memory&ref="+key+"&depth=1&direction=out", fx.Token, nil)
		graph = decodeBodyAt[memory.GraphResult](t, traverseRec, http.StatusOK)
		if len(graph.Edges) != 0 || len(graph.Nodes) != 0 {
			t.Fatalf("graph after edge retire = %+v", graph)
		}

		badTraverse := env.doWithToken(http.MethodGet,
			base+"/graph/traverse?kind=memory&ref="+key+"&depth=9&direction=out", fx.Token, nil)
		assertError(t, badTraverse, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("cross org denial", func(t *testing.T) {
		fxB := env.newProjectFixture("Memory Beta")
		for _, tc := range []struct {
			method string
			target string
			body   any
		}{
			{http.MethodGet, base + "/memories", nil},
			{http.MethodPost, base + "/memories", map[string]any{"key": "x", "content": "y", "rationale": "z"}},
			{http.MethodPost, base + "/memories/index", map[string]any{"key": key}},
			{http.MethodPost, base + "/search", map[string]any{"query": "blue-green"}},
		} {
			rec := env.doWithToken(tc.method, tc.target, fxB.Token, tc.body)
			assertError(t, rec, http.StatusNotFound, "not_found", "")
		}
		rec := env.doWithToken(http.MethodGet, "/v1/projects/prj_00000000000000000000000000000000/memories", fx.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
	})
}
