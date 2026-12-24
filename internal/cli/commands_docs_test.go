package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/docssync"
)

type docsCLIResult struct {
	stdout string
	stderr string
	err    error
}

func runDocsCommand(t *testing.T, args []string, env map[string]string) docsCLIResult {
	t.Helper()
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	r := &runner{
		ctx:    context.Background(),
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		getenv: func(key string) string { return env[key] },
		cwd:    t.TempDir(),
	}
	err := r.dispatchDocs(args)
	return docsCLIResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func writeDocsCLIFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func docsSHA256(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

type cliFakeMemory struct {
	content  string
	digest   string
	headHash string
	revision int
}

type docsFakeAPI struct {
	t              *testing.T
	memories       map[string]*cliFakeMemory
	postBodies     []map[string]any
	listRequests   []int
	failPostStatus int
	requests       int
}

func newDocsFakeAPI(t *testing.T) *docsFakeAPI {
	t.Helper()
	return &docsFakeAPI{t: t, memories: map[string]*cliFakeMemory{}}
}

func (f *docsFakeAPI) start() *httptest.Server {
	f.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *docsFakeAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests++
	w.Header().Set("Content-Type", "application/json")
	base := "/v1/projects/prj_1"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+"/memories":
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		f.listRequests = append(f.listRequests, offset)
		keys := make([]string, 0, len(f.memories))
		for key := range f.memories {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		items := make([]map[string]any, 0, len(keys))
		for _, key := range keys {
			m := f.memories[key]
			items = append(items, map[string]any{
				"key": key, "digest": m.digest, "revision": m.revision, "head_hash": m.headHash,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"memories": items, "limit": 200, "offset": offset, "truncated": false,
		})
	case r.Method == http.MethodGet && r.URL.Path == base+"/memories/by-key":
		key := r.URL.Query().Get("key")
		m, ok := f.memories[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "not_found", "message": "memory not found"},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"key": key, "content": m.content, "digest": m.digest,
			"head_hash": m.headHash, "revision": m.revision, "archived": false,
		})
	case r.Method == http.MethodPost && r.URL.Path == base+"/memories":
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		f.postBodies = append(f.postBodies, body)
		if f.failPostStatus != 0 {
			w.WriteHeader(f.failPostStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code": "forbidden", "message": "administrative human role (owner or admin) is required for skip_redaction",
				},
			})
			return
		}
		key, _ := body["key"].(string)
		content, _ := body["content"].(string)
		expected, hasExpected := body["expected_parent_hash"].(string)
		existing := f.memories[key]
		if existing != nil {
			if !hasExpected || expected != existing.headHash {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{"code": "stale_revision", "message": "head hash mismatch"},
				})
				return
			}
		} else if hasExpected && expected != "" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "stale_revision", "message": "memory does not exist"},
			})
			return
		}
		revision := 1
		if existing != nil {
			revision = existing.revision + 1
		}
		headHash := fmt.Sprintf("hash-%s-%d", key, revision)
		digest, _ := body["digest"].(string)
		f.memories[key] = &cliFakeMemory{content: content, digest: digest, headHash: headHash, revision: revision}
		status := http.StatusOK
		if existing == nil {
			status = http.StatusCreated
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"created": existing == nil, "memory": map[string]any{"key": key}})
	default:
		http.NotFound(w, r)
	}
}

func TestDocsSyncDryRunJSONAndReadable(t *testing.T) {
	root := t.TempDir()
	writeDocsCLIFile(t, root, "README.md", "root readme\n")
	writeDocsCLIFile(t, root, "docs/guide.md", "guide new\n")
	writeDocsCLIFile(t, root, "docs/zz-guide.md", "guide new\n")
	writeDocsCLIFile(t, root, "TODO.md", "ignored\n")
	writeDocsCLIFile(t, root, ".git/docs/ignored.md", "ignored\n")

	fake := newDocsFakeAPI(t)
	fake.memories["docs/guide"] = &cliFakeMemory{
		content: "guide old\n", digest: "old-digest", headHash: "head-guide", revision: 1,
	}
	fake.memories["docs/stale"] = &cliFakeMemory{
		content: "stale\n", digest: "stale-digest", headHash: "head-stale", revision: 2,
	}
	srv := fake.start()
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "normal-secret-token",
	}

	jsonRes := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", root, "--json"}, env)
	if jsonRes.err != nil {
		t.Fatalf("docs sync --json: %v", jsonRes.err)
	}
	if jsonRes.stderr != "" {
		t.Fatalf("stderr = %q, want empty", jsonRes.stderr)
	}
	var report docssync.Report
	if err := json.Unmarshal([]byte(jsonRes.stdout), &report); err != nil {
		t.Fatalf("decode JSON report: %v; stdout=%q", err, jsonRes.stdout)
	}
	if report.Mode != "dry-run" || report.Summary.New != 1 || report.Summary.Changed != 1 ||
		report.Summary.StaleOrMissing != 1 || report.Summary.Duplicates != 1 || report.Summary.Applied != 0 {
		t.Fatalf("report summary = %+v", report.Summary)
	}
	if len(fake.postBodies) != 0 {
		t.Fatalf("dry-run posted %d memories, want 0", len(fake.postBodies))
	}
	if strings.Contains(jsonRes.stdout, "normal-secret-token") {
		t.Fatalf("stdout leaked token")
	}
	if strings.Contains(jsonRes.stdout, "TODO.md") || strings.Contains(jsonRes.stdout, ".git/docs/ignored.md") {
		t.Fatalf("excluded files appeared in report: %s", jsonRes.stdout)
	}

	textRes := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", root}, env)
	if textRes.err != nil {
		t.Fatalf("docs sync text: %v", textRes.err)
	}
	for _, want := range []string{
		"docs sync mode=dry-run", "new=1", "changed=1", "stale_or_missing=1", "duplicates=1",
		"new:", "docs/guide.md", "stale_or_missing:", "docs/stale", "duplicates:",
	} {
		if !strings.Contains(textRes.stdout, want) {
			t.Fatalf("text output missing %q:\n%s", want, textRes.stdout)
		}
	}
	if strings.Contains(textRes.stdout, "normal-secret-token") {
		t.Fatalf("text stdout leaked token")
	}
}

func TestDocsSyncApplyPersistsAndSecondRunIsIdempotent(t *testing.T) {
	root := t.TempDir()
	writeDocsCLIFile(t, root, "docs/new.md", "new\n")
	writeDocsCLIFile(t, root, "docs/changed.md", "changed new\n")
	fake := newDocsFakeAPI(t)
	fake.memories["docs/changed"] = &cliFakeMemory{
		content: "changed old\n", digest: "old-digest", headHash: "head-changed", revision: 3,
	}
	srv := fake.start()
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "admin-token",
	}

	first := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", root, "--apply", "--json"}, env)
	if first.err != nil {
		t.Fatalf("apply first: %v", first.err)
	}
	var firstReport docssync.Report
	if err := json.Unmarshal([]byte(first.stdout), &firstReport); err != nil {
		t.Fatalf("decode first report: %v; stdout=%q", err, first.stdout)
	}
	if firstReport.Summary.New != 1 || firstReport.Summary.Changed != 1 || firstReport.Summary.Applied != 2 {
		t.Fatalf("first summary = %+v", firstReport.Summary)
	}
	if len(fake.postBodies) != 2 {
		t.Fatalf("post count = %d, want 2", len(fake.postBodies))
	}
	newBody := fake.postBodies[0]
	if newBody["key"] != "docs/new" || newBody["skip_redaction"] != true ||
		newBody["rationale"] != "docs sync from docs/new.md" || newBody["digest"] != docsSHA256("new\n") ||
		newBody["content"] != "new\n" {
		t.Fatalf("new body = %#v", newBody)
	}
	if _, has := newBody["expected_parent_hash"]; has {
		t.Fatalf("new body must omit expected_parent_hash: %#v", newBody)
	}
	changedBody := fake.postBodies[1]
	if changedBody["key"] != "docs/changed" || changedBody["skip_redaction"] != true ||
		changedBody["rationale"] != "docs sync from docs/changed.md" ||
		changedBody["digest"] != docsSHA256("changed new\n") ||
		changedBody["content"] != "changed new\n" ||
		changedBody["expected_parent_hash"] != "head-changed" {
		t.Fatalf("changed body = %#v", changedBody)
	}

	second := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", root, "--apply", "--json"}, env)
	if second.err != nil {
		t.Fatalf("apply second: %v", second.err)
	}
	var secondReport docssync.Report
	if err := json.Unmarshal([]byte(second.stdout), &secondReport); err != nil {
		t.Fatalf("decode second report: %v; stdout=%q", err, second.stdout)
	}
	if secondReport.Summary.New != 0 || secondReport.Summary.Changed != 0 ||
		secondReport.Summary.Applied != 0 || secondReport.Summary.Unchanged != 2 {
		t.Fatalf("second summary = %+v", secondReport.Summary)
	}
	if len(fake.postBodies) != 2 {
		t.Fatalf("second run posted extra bodies: %d", len(fake.postBodies))
	}
}

func TestDocsSyncApplyForbiddenSurfacesClearError(t *testing.T) {
	root := t.TempDir()
	writeDocsCLIFile(t, root, "docs/new.md", "new\n")
	fake := newDocsFakeAPI(t)
	fake.failPostStatus = http.StatusForbidden
	srv := fake.start()
	res := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", root, "--apply"}, map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "agent-token",
	})
	if res.err == nil {
		t.Fatal("apply forbidden succeeded, want error")
	}
	for _, want := range []string{"403", "forbidden", "skip_redaction", "administrative"} {
		if !strings.Contains(res.err.Error(), want) {
			t.Fatalf("error %q does not contain %q", res.err, want)
		}
	}
	if res.stdout != "" {
		t.Fatalf("stdout = %q, want empty on error", res.stdout)
	}
}

func TestDocsSyncFlagsAndHelp(t *testing.T) {
	srv, called := newUncalledServer(t)
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}

	t.Run("missing token", func(t *testing.T) {
		res := runDocsCommand(t, []string{"sync", "--project", "prj_1", "--root", "."}, map[string]string{"CORVO_URL": srv.URL})
		var ue *usageError
		if !errors.As(res.err, &ue) || !strings.Contains(res.err.Error(), "CORVO_TOKEN") {
			t.Fatalf("err = %v, want CORVO_TOKEN usage error", res.err)
		}
	})

	usageCases := [][]string{
		{"sync", "--root", "."},
		{"sync", "--project", "prj_1", "--root", "   "},
		{"bogus"},
		{"sync", "--project", "prj_1", "extra"},
		{"sync", "--bogus"},
	}
	for _, args := range usageCases {
		res := runDocsCommand(t, args, env)
		var ue *usageError
		if !errors.As(res.err, &ue) {
			t.Fatalf("args %v err = %v, want usageError", args, res.err)
		}
	}

	helpCases := []struct {
		args  []string
		usage string
	}{
		{[]string{"--help"}, docsUsage},
		{[]string{"sync", "--help"}, docsSyncUsage},
	}
	for _, tc := range helpCases {
		res := runDocsCommand(t, tc.args, env)
		var hr *helpRequest
		if !errors.As(res.err, &hr) {
			t.Fatalf("args %v err = %v, want helpRequest", tc.args, res.err)
		}
		if hr.usage != tc.usage {
			t.Fatalf("args %v help usage mismatch", tc.args)
		}
	}
	if called.Load() {
		t.Fatal("usage/help requests must not contact the API")
	}
}
