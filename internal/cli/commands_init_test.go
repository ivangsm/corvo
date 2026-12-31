package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/projectconfig"
)

func TestInitCreatesProjectWritesBindingAndSyncsDocs(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Init Test\n\nRepository knowledge.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stored []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workspaces": []map[string]any{{"id": "wsp_1", "name": "Birdple"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if body["workspace_id"] != "wsp_1" || body["name"] != filepath.Base(repo) {
				t.Errorf("unexpected project create body: %#v", body)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "prj_new", "name": body["name"], "workspace_id": "wsp_1",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_new/workflow":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"workflow not found"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/prj_new/workflow":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			if body["name"] != "Default" || body["definition"] == nil {
				t.Errorf("unexpected workflow body: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "wf_1", "version": 1})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_new/memories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"memories": []map[string]any{}, "limit": 200, "offset": 0, "truncated": false,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/prj_new/memories":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			stored = append(stored, body)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"created": true, "memory": map[string]any{"key": body["key"]},
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	env := map[string]string{
		"HOME":        home,
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": "token-secret",
	}
	res := runCLI(t, []string{"init", "--root", repo}, "", env)
	if res.code != ExitOK {
		t.Fatalf("init failed: code=%d stderr=%s stdout=%s", res.code, res.stderr, res.stdout)
	}
	var out struct {
		ProjectID   string `json:"project_id"`
		ProjectNew  bool   `json:"project_created"`
		WorkspaceID string `json:"workspace_id"`
		Binding     string `json:"binding"`
		Docs        struct {
			Mode    string `json:"mode"`
			Applied []any  `json:"applied"`
		} `json:"docs"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
		t.Fatalf("decode init output: %v; raw=%s", err, res.stdout)
	}
	if out.ProjectID != "prj_new" || out.WorkspaceID != "wsp_1" || !out.ProjectNew {
		t.Fatalf("unexpected init result: %+v", out)
	}
	if out.Docs.Mode != "apply" || len(out.Docs.Applied) != 1 {
		t.Fatalf("docs sync not applied: %+v", out.Docs)
	}
	if len(stored) != 1 || stored[0]["skip_redaction"] != true {
		t.Fatalf("unexpected memory writes: %#v", stored)
	}
	binding, path, ok, err := projectconfig.Find(repo)
	if err != nil || !ok || binding.ProjectID != "prj_new" || binding.WorkspaceID != "wsp_1" {
		t.Fatalf("binding=%+v path=%s ok=%v err=%v", binding, path, ok, err)
	}
	if !strings.HasSuffix(path, filepath.Join(".corvo", "project.json")) {
		t.Fatalf("unexpected binding path: %s", path)
	}

	current := runCLI(t, []string{"projects", "current", "--cwd", repo, "--id-only"}, "", env)
	if current.code != ExitOK || strings.TrimSpace(current.stdout) != "prj_new" {
		t.Fatalf("projects current = code=%d stdout=%q stderr=%q", current.code, current.stdout, current.stderr)
	}
}

func TestInitRejectsInvalidExistingBinding(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := projectconfig.Write(repo, projectconfig.Binding{ProjectID: "prj_missing", WorkspaceID: "wsp_1"}); err != nil {
		t.Fatal(err)
	}
	var called []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = append(called, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
			_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []map[string]any{{"id": "wsp_1", "name": "Birdple"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{{"id": "prj_other", "workspace_id": "wsp_1", "name": "Other"}}})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()
	env := map[string]string{"HOME": t.TempDir(), "CORVO_URL": srv.URL, "CORVO_TOKEN": "token"}
	res := runCLI(t, []string{"init", "--root", repo, "--skip-docs"}, "", env)
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
	}
	if strings.TrimSpace(res.stdout) != "" {
		t.Fatalf("invalid binding produced success stdout: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "prj_missing") || !strings.Contains(res.stderr, "not found") {
		t.Fatalf("stderr = %q, want clear missing project error", res.stderr)
	}
	if len(called) == 0 {
		t.Fatalf("expected API validation calls")
	}
}

func TestInitExistingBindingLoadsRealNamesAndValidates(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := projectconfig.Write(repo, projectconfig.Binding{ProjectID: "prj_existing", WorkspaceID: "wsp_1"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
			_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []map[string]any{{"id": "wsp_1", "name": "Real Workspace"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{{"id": "prj_existing", "workspace_id": "wsp_1", "name": "Real Project"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_existing/workflow":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"workflow not found"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/prj_existing/workflow":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "wf_1", "version": 1})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()
	env := map[string]string{"HOME": t.TempDir(), "CORVO_URL": srv.URL, "CORVO_TOKEN": "token"}
	res := runCLI(t, []string{"init", "--root", repo, "--skip-docs"}, "", env)
	if res.code != ExitOK {
		t.Fatalf("init failed: code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
	var out initResult
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
		t.Fatalf("decode init output: %v raw=%s", err, res.stdout)
	}
	if out.ProjectID != "prj_existing" || out.ProjectName != "Real Project" ||
		out.WorkspaceID != "wsp_1" || out.WorkspaceName != "Real Workspace" || out.ProjectNew || out.WorkspaceNew {
		t.Fatalf("unexpected init result: %+v", out)
	}
}

func TestInitExistingBindingRejectsConflictingFlags(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := projectconfig.Write(repo, projectconfig.Binding{ProjectID: "prj_existing", WorkspaceID: "wsp_1"}); err != nil {
		t.Fatal(err)
	}
	res := runCLI(t, []string{"init", "--root", repo, "--name", "Other", "--skip-docs"}, "", map[string]string{"HOME": t.TempDir()})
	if res.code != ExitUsage {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitUsage, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "existing binding") || strings.TrimSpace(res.stdout) != "" {
		t.Fatalf("stderr=%q stdout=%q, want conflicting flag error without success output", res.stderr, res.stdout)
	}
}

func TestInitPaginatesWorkspacesAndProjects(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	projectName := filepath.Base(repo)
	var created bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
			if r.URL.Query().Get("offset") == "200" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"workspaces": []map[string]any{{"id": "wsp_1", "name": "Birdple"}},
					"limit":      200, "offset": 200, "truncated": false,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workspaces": []map[string]any{{"id": "wsp_other", "name": "Other"}},
				"limit":      200, "offset": 0, "truncated": true, "next_offset": 200,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			if r.URL.Query().Get("workspace_id") != "wsp_1" {
				t.Errorf("projects query workspace_id = %q, want wsp_1", r.URL.Query().Get("workspace_id"))
			}
			if r.URL.Query().Get("offset") == "200" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"projects": []map[string]any{{"id": "prj_existing", "workspace_id": "wsp_1", "name": projectName}},
					"limit":    200, "offset": 200, "truncated": false,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{{"id": "prj_other", "workspace_id": "wsp_1", "name": "Other"}},
				"limit":    200, "offset": 0, "truncated": true, "next_offset": 200,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects":
			created = true
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_existing/workflow":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"workflow not found"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/prj_existing/workflow":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "wf_1", "version": 1})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()
	env := map[string]string{"HOME": t.TempDir(), "CORVO_URL": srv.URL, "CORVO_TOKEN": "token"}
	res := runCLI(t, []string{"init", "--root", repo, "--workspace", "Birdple", "--skip-docs"}, "", env)
	if res.code != ExitOK {
		t.Fatalf("init failed: code=%d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
	if created {
		t.Fatalf("init created a duplicate project instead of reusing the project found on page 2")
	}
	var out initResult
	if err := json.Unmarshal([]byte(res.stdout), &out); err != nil {
		t.Fatalf("decode init output: %v raw=%s", err, res.stdout)
	}
	if out.ProjectID != "prj_existing" || out.WorkspaceID != "wsp_1" || out.ProjectNew {
		t.Fatalf("unexpected init result: %+v", out)
	}
	binding, _, ok, err := projectconfig.Find(repo)
	if err != nil || !ok || binding.ProjectID != "prj_existing" || binding.WorkspaceID != "wsp_1" {
		t.Fatalf("binding=%+v ok=%v err=%v", binding, ok, err)
	}
}

func TestInitReportsPartialFailuresWithoutSuccessOutput(t *testing.T) {
	t.Run("binding write failure", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		corvoDir := filepath.Join(repo, ".corvo")
		if err := os.MkdirAll(corvoDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(corvoDir, 0o755) })
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
				_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []map[string]any{{"id": "wsp_1", "name": "Birdple"}}})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
				_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/v1/projects":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "prj_partial", "workspace_id": "wsp_1", "name": filepath.Base(repo)})
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()
		env := map[string]string{"HOME": t.TempDir(), "CORVO_URL": srv.URL, "CORVO_TOKEN": "token"}
		res := runCLI(t, []string{"init", "--root", repo, "--skip-docs"}, "", env)
		if res.code != ExitRuntime {
			t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
		}
		if strings.TrimSpace(res.stdout) != "" {
			t.Fatalf("partial failure produced success stdout: %q", res.stdout)
		}
		if !strings.Contains(res.stderr, "prj_partial") || !strings.Contains(res.stderr, "binding") {
			t.Fatalf("stderr = %q, want partial binding failure details", res.stderr)
		}
	})

	t.Run("docs sync failure", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Docs failure\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
				_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []map[string]any{{"id": "wsp_1", "name": "Birdple"}}})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
				_ = json.NewEncoder(w).Encode(map[string]any{"projects": []map[string]any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/v1/projects":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "prj_docs_fail", "workspace_id": "wsp_1", "name": filepath.Base(repo)})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_docs_fail/workflow":
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"workflow not found"}}`)
			case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/prj_docs_fail/workflow":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "wf_1", "version": 1})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/prj_docs_fail/memories":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"manifest failed"}}`)
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
			}
		}))
		defer srv.Close()
		env := map[string]string{"HOME": t.TempDir(), "CORVO_URL": srv.URL, "CORVO_TOKEN": "token"}
		res := runCLI(t, []string{"init", "--root", repo}, "", env)
		if res.code != ExitRuntime {
			t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
		}
		if strings.TrimSpace(res.stdout) != "" {
			t.Fatalf("docs failure produced success stdout: %q", res.stdout)
		}
		if !strings.Contains(res.stderr, "prj_docs_fail") || !strings.Contains(res.stderr, "documentation sync failed") {
			t.Fatalf("stderr = %q, want partial docs failure details", res.stderr)
		}
		binding, path, ok, err := projectconfig.Find(repo)
		if err != nil || !ok || binding.ProjectID != "prj_docs_fail" {
			t.Fatalf("binding after docs failure = %+v %q ok=%v err=%v", binding, path, ok, err)
		}
	})
}
