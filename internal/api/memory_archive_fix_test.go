package api_test

import (
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
)

func TestMemoryArchiveImmediateRetrievalAndRestoreIndex(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Archive Immediate")
	base := "/v1/projects/" + fx.Project.ID
	key := "archive/immediate"

	created := decodeBodyAt[memory.StoreResult](t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":       key,
		"content":   "archivetopic immediate purge content",
		"rationale": "archive fixture",
	}), http.StatusCreated)
	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories/index", fx.Token, map[string]any{"key": key}), http.StatusOK)

	searchHits := func() []retrieval.SearchHit {
		t.Helper()
		rec := env.doWithToken(http.MethodPost, base+"/search", fx.Token, map[string]any{
			"query": "archivetopic",
			"mode":  "lexical",
		})
		res := decodeBodyAt[retrieval.SearchResult](t, rec, http.StatusOK)
		return res.Hits
	}
	citationCount := func() int {
		t.Helper()
		rec := env.doWithToken(http.MethodPost, base+"/context", fx.Token, map[string]any{
			"query":         "archivetopic",
			"mode":          "lexical",
			"budget_tokens": 500,
			"max_snippets":  5,
		})
		pack := decodeBodyAt[retrieval.ContextPack](t, rec, http.StatusOK)
		return len(pack.Citations)
	}
	if hits := searchHits(); len(hits) != 1 || hits[0].MemoryKey != key {
		t.Fatalf("pre-archive search hits = %+v", hits)
	}
	if got := citationCount(); got != 1 {
		t.Fatalf("pre-archive context citations = %d, want 1", got)
	}

	archived := decodeBodyAt[memory.Memory](t,
		env.doWithToken(http.MethodPost, base+"/memories/archive", fx.Token, map[string]any{
			"key":    key,
			"reason": "immediate test",
		}), http.StatusOK)
	if !archived.Archived {
		t.Fatalf("archived flag false: %+v", archived)
	}
	if hits := searchHits(); len(hits) != 0 {
		t.Fatalf("search returned archived memory immediately after archive: %+v", hits)
	}
	if got := citationCount(); got != 0 {
		t.Fatalf("context returned %d citations for archived memory immediately after archive", got)
	}

	assertError(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":                  key,
		"content":              "should fail",
		"rationale":            "archived edit",
		"expected_parent_hash": created.Memory.HeadHash,
		"forced":               true,
	}), http.StatusConflict, "conflict", "")

	assertError(t, env.doWithToken(http.MethodPost, base+"/memories/index", fx.Token, map[string]any{"key": key}),
		http.StatusConflict, "conflict", "")

	restored := decodeBodyAt[memory.Memory](t,
		env.doWithToken(http.MethodPost, base+"/memories/restore", fx.Token, map[string]any{"key": key}),
		http.StatusOK)
	if restored.Archived {
		t.Fatalf("restore result still archived: %+v", restored)
	}
	if hits := searchHits(); len(hits) != 1 || hits[0].MemoryKey != key {
		t.Fatalf("search after restore hits = %+v, want immediate index recovery", hits)
	}
	if got := citationCount(); got != 1 {
		t.Fatalf("context citations after restore = %d, want 1", got)
	}

	updated := decodeBodyAt[memory.StoreResult](t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":                  key,
		"content":              "archivetopic updated after restore content",
		"rationale":            "post restore edit",
		"expected_parent_hash": restored.HeadHash,
	}), http.StatusOK)
	if updated.Memory.Revision != 2 {
		t.Fatalf("revision after restored edit = %d, want 2", updated.Memory.Revision)
	}
	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories/index", fx.Token, map[string]any{"key": key}), http.StatusOK)
}
