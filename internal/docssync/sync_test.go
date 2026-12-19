package docssync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ivangsm/corvo/internal/client"
)

type fakeMemory struct {
	Content   string
	Digest    string
	HeadHash  string
	Revision  int
	Archived  bool
	UpdatedAt string
}

type fakeMemoryAPI struct {
	t *testing.T

	mu             sync.Mutex
	memories       map[string]*fakeMemory
	postBodies     []map[string]any
	getByKeyKeys   []string
	listRequests   []url.Values
	archiveCalls   int
	failPostStatus int
}

func newFakeMemoryAPI(t *testing.T) *fakeMemoryAPI {
	t.Helper()
	return &fakeMemoryAPI{t: t, memories: map[string]*fakeMemory{}}
}

func (f *fakeMemoryAPI) set(key string, memory fakeMemory) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy := memory
	f.memories[key] = &copy
}

func (f *fakeMemoryAPI) start() *httptest.Server {
	f.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeMemoryAPI) client() *client.Client {
	f.t.Helper()
	cl, err := client.New(client.Config{BaseURL: f.start().URL, Token: "test-token"})
	if err != nil {
		f.t.Fatalf("client.New: %v", err)
	}
	return cl
}

func (f *fakeMemoryAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	base := "/v1/projects/prj_1"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+"/memories":
		f.listRequests = append(f.listRequests, r.URL.Query())
		limit := manifestPageLimit
		if raw := r.URL.Query().Get("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed <= 0 || parsed > manifestPageLimit {
				writeAPIError(w, http.StatusBadRequest, "invalid_argument", "invalid limit")
				return
			}
			limit = parsed
		}
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 {
				writeAPIError(w, http.StatusBadRequest, "invalid_argument", "invalid offset")
				return
			}
			offset = parsed
		}
		keys := make([]string, 0, len(f.memories))
		for key, memory := range f.memories {
			if !memory.Archived {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		type manifest struct {
			Key      string `json:"key"`
			Digest   string `json:"digest"`
			Revision int    `json:"revision"`
			HeadHash string `json:"head_hash"`
		}
		items := make([]manifest, 0)
		start := offset
		if start > len(keys) {
			start = len(keys)
		}
		end := start + limit
		if end > len(keys) {
			end = len(keys)
		}
		for _, key := range keys[start:end] {
			memory := f.memories[key]
			items = append(items, manifest{
				Key: key, Digest: memory.Digest, Revision: memory.Revision, HeadHash: memory.HeadHash,
			})
		}
		resp := map[string]any{
			"memories":  items,
			"limit":     limit,
			"offset":    offset,
			"truncated": end < len(keys),
		}
		if end < len(keys) {
			resp["next_offset"] = end
		}
		_ = json.NewEncoder(w).Encode(resp)

	case r.Method == http.MethodGet && r.URL.Path == base+"/memories/by-key":
		key := r.URL.Query().Get("key")
		f.getByKeyKeys = append(f.getByKeyKeys, key)
		memory, ok := f.memories[key]
		if !ok {
			writeAPIError(w, http.StatusNotFound, "not_found", "memory not found")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":        "mem_" + key,
			"key":       key,
			"content":   memory.Content,
			"digest":    memory.Digest,
			"head_hash": memory.HeadHash,
			"revision":  memory.Revision,
			"archived":  memory.Archived,
		})

	case r.Method == http.MethodPost && r.URL.Path == base+"/memories":
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_argument", "bad json")
			return
		}
		f.postBodies = append(f.postBodies, body)
		if f.failPostStatus != 0 {
			writeAPIError(w, f.failPostStatus, "forbidden", "administrative human role (owner or admin) is required for skip_redaction")
			return
		}
		key, _ := body["key"].(string)
		content, _ := body["content"].(string)
		expected, hasExpected := body["expected_parent_hash"].(string)
		existing := f.memories[key]
		if existing != nil {
			if !hasExpected || expected != existing.HeadHash {
				writeAPIError(w, http.StatusConflict, "stale_revision", "head hash mismatch")
				return
			}
		} else if hasExpected && expected != "" {
			writeAPIError(w, http.StatusConflict, "stale_revision", "memory does not exist")
			return
		}
		created := existing == nil
		revision := 1
		if existing != nil {
			revision = existing.Revision + 1
		}
		digest, _ := body["digest"].(string)
		headHash := fmt.Sprintf("hash-%s-%d", key, revision)
		f.memories[key] = &fakeMemory{
			Content: content, Digest: digest, HeadHash: headHash, Revision: revision, UpdatedAt: "2026-12-18T00:00:00Z",
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"created": created,
			"memory": map[string]any{
				"id": "mem_" + key, "key": key, "content": content, "digest": digest,
				"head_hash": headHash, "revision": revision,
			},
		})

	case r.Method == http.MethodPost && r.URL.Path == base+"/memories/archive":
		f.archiveCalls++
		writeAPIError(w, http.StatusBadRequest, "invalid_argument", "archive must not be called")
	default:
		http.NotFound(w, r)
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"code": code, "message": message, "retryable": false},
	})
}

func TestSyncDryRunAndApplyIdempotent(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/a.md", "alpha\n")
	writeTestFile(t, root, "docs/b.md", "beta\n")
	writeTestFile(t, root, "docs/c.md", "gamma new\n")
	writeTestFile(t, root, "docs/d.md", "delta\n")
	writeTestFile(t, root, "docs/new.md", "new\n")
	writeTestFile(t, root, "docs/dup.md", "alpha\n")

	fake := newFakeMemoryAPI(t)
	fake.set("docs/a", fakeMemory{Content: "alpha\n", Digest: sha256Hex("alpha\n"), HeadHash: "head-a", Revision: 1})
	fake.set("docs/b", fakeMemory{Content: "beta\n", Digest: "", HeadHash: "head-b", Revision: 2})
	fake.set("docs/c", fakeMemory{Content: "gamma old\n", Digest: "old-digest", HeadHash: "head-c", Revision: 3})
	fake.set("docs/d", fakeMemory{Content: "delta\n", Digest: "different-digest", HeadHash: "head-d", Revision: 4})
	fake.set("docs/stale", fakeMemory{Content: "stale\n", Digest: "stale-digest", HeadHash: "head-stale", Revision: 5})
	cl := fake.client()

	// Dry-run twice: pure report and idempotent.
	first, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root})
	if err != nil {
		t.Fatalf("dry-run Sync: %v", err)
	}
	fake.getByKeyKeys = nil
	second, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root})
	if err != nil {
		t.Fatalf("dry-run Sync second: %v", err)
	}
	if len(fake.postBodies) != 0 || fake.archiveCalls != 0 {
		t.Fatalf("dry-run mutated remote state: posts=%d archive=%d", len(fake.postBodies), fake.archiveCalls)
	}
	if first.Mode != "dry-run" || first.Summary.Discovered != 6 || first.Summary.Canonical != 5 ||
		first.Summary.New != 1 || first.Summary.Changed != 1 || first.Summary.Unchanged != 3 ||
		first.Summary.StaleOrMissing != 1 || first.Summary.Duplicates != 1 || first.Summary.Applied != 0 {
		t.Fatalf("unexpected dry-run summary: %+v", first.Summary)
	}
	if first.Summary != second.Summary || len(first.New) != len(second.New) || len(first.Changed) != len(second.Changed) {
		t.Fatalf("dry-run report changed between runs: first=%+v second=%+v", first.Summary, second.Summary)
	}
	if len(first.New) != 1 || first.New[0].Key != "docs/new" || first.New[0].Path != "docs/new.md" || first.New[0].Digest != sha256Hex("new\n") {
		t.Fatalf("new = %#v", first.New)
	}
	if len(first.Changed) != 1 || first.Changed[0].Key != "docs/c" || first.Changed[0].Path != "docs/c.md" ||
		first.Changed[0].parentHash != "head-c" {
		t.Fatalf("changed = %#v", first.Changed)
	}
	if len(first.Unchanged) != 3 || first.Unchanged[0].Key != "docs/a" || first.Unchanged[1].Key != "docs/b" ||
		first.Unchanged[2].Key != "docs/d" {
		t.Fatalf("unchanged = %#v", first.Unchanged)
	}
	if len(first.StaleOrMissing) != 1 || first.StaleOrMissing[0].Key != "docs/stale" {
		t.Fatalf("stale_or_missing = %#v", first.StaleOrMissing)
	}
	if len(first.Duplicates) != 1 || first.Duplicates[0].Path != "docs/dup.md" ||
		first.Duplicates[0].CanonicalPath != "docs/a.md" {
		t.Fatalf("duplicates = %#v", first.Duplicates)
	}
	wantGetKeys := []string{"docs/b", "docs/c", "docs/d"}
	if strings.Join(fake.getByKeyKeys, ",") != strings.Join(wantGetKeys, ",") {
		t.Fatalf("by-key verification keys = %v, want %v", fake.getByKeyKeys, wantGetKeys)
	}

	// Apply creates the new key and updates the changed key with OCC.
	applied, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root, Apply: true})
	if err != nil {
		t.Fatalf("apply Sync: %v", err)
	}
	if applied.Mode != "apply" || applied.Summary.Applied != 2 || len(applied.Applied) != 2 {
		t.Fatalf("apply summary = %+v applied=%#v", applied.Summary, applied.Applied)
	}
	if len(fake.postBodies) != 2 {
		t.Fatalf("post count = %d, want 2", len(fake.postBodies))
	}
	newBody := fake.postBodies[0]
	if newBody["key"] != "docs/new" || newBody["content"] != "new\n" ||
		newBody["rationale"] != "docs sync from docs/new.md" || newBody["digest"] != sha256Hex("new\n") ||
		newBody["skip_redaction"] != true {
		t.Fatalf("new POST body = %#v", newBody)
	}
	if _, has := newBody["expected_parent_hash"]; has {
		t.Fatalf("new POST must not include expected_parent_hash: %#v", newBody)
	}
	changedBody := fake.postBodies[1]
	if changedBody["key"] != "docs/c" || changedBody["content"] != "gamma new\n" ||
		changedBody["rationale"] != "docs sync from docs/c.md" || changedBody["digest"] != sha256Hex("gamma new\n") ||
		changedBody["skip_redaction"] != true || changedBody["expected_parent_hash"] != "head-c" {
		t.Fatalf("changed POST body = %#v", changedBody)
	}
	if fake.archiveCalls != 0 {
		t.Fatalf("archive called %d times, want 0", fake.archiveCalls)
	}

	// Second apply run is idempotent: zero changes, zero POSTs, stale still reported only.
	again, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root, Apply: true})
	if err != nil {
		t.Fatalf("apply Sync second: %v", err)
	}
	if again.Summary.New != 0 || again.Summary.Changed != 0 || again.Summary.Applied != 0 ||
		again.Summary.Unchanged != 5 || again.Summary.StaleOrMissing != 1 {
		t.Fatalf("second apply summary = %+v", again.Summary)
	}
	if len(again.Applied) != 0 || len(fake.postBodies) != 2 {
		t.Fatalf("second apply mutated state: applied=%d posts=%d", len(again.Applied), len(fake.postBodies))
	}
	if len(again.StaleOrMissing) != 1 || again.StaleOrMissing[0].Key != "docs/stale" {
		t.Fatalf("stale after apply = %#v", again.StaleOrMissing)
	}
}

func TestSyncApplyForbiddenErrorIsClear(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/new.md", "new\n")
	fake := newFakeMemoryAPI(t)
	fake.failPostStatus = http.StatusForbidden
	cl := fake.client()

	report, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root, Apply: true})
	if err == nil {
		t.Fatal("apply with 403 succeeded, want error")
	}
	for _, want := range []string{"403", "forbidden", "skip_redaction", "administrative"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	if len(report.Applied) != 0 {
		t.Fatalf("applied = %#v, want none", report.Applied)
	}
}

func TestSyncPaginatesManifest(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/local.md", "local\n")
	fake := newFakeMemoryAPI(t)
	for i := 0; i < 205; i++ {
		key := fmt.Sprintf("docs/stale-%03d", i)
		fake.set(key, fakeMemory{Content: "stale\n", Digest: sha256Hex("stale\n"), HeadHash: "head", Revision: 1})
	}
	cl := fake.client()

	report, err := Sync(context.Background(), cl, Options{ProjectID: "prj_1", Root: root})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if report.Summary.New != 1 || report.Summary.StaleOrMissing != 205 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if len(fake.listRequests) != 2 {
		t.Fatalf("list requests = %d, want 2", len(fake.listRequests))
	}
	for i, req := range fake.listRequests {
		if req.Get("limit") != "200" {
			t.Fatalf("request %d limit = %q, want 200", i, req.Get("limit"))
		}
		wantOffset := strconv.Itoa(i * 200)
		if req.Get("offset") != wantOffset {
			t.Fatalf("request %d offset = %q, want %q", i, req.Get("offset"), wantOffset)
		}
	}
}
