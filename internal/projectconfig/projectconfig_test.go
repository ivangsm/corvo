package projectconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindWalksUpAndValidates(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "internal", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	path, err := Write(root, Binding{ProjectID: "prj_1", WorkspaceID: "wsp_1"})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	binding, foundPath, ok, err := Find(sub)
	if err != nil || !ok {
		t.Fatalf("Find: ok=%v err=%v", ok, err)
	}
	if binding.ProjectID != "prj_1" || binding.WorkspaceID != "wsp_1" {
		t.Fatalf("unexpected binding: %+v", binding)
	}
	if foundPath != path {
		t.Fatalf("path = %q, want %q", foundPath, path)
	}
	repoRoot, err := RepoRoot(sub)
	if err != nil || repoRoot != root {
		t.Fatalf("RepoRoot = %q, %v; want %q", repoRoot, err, root)
	}
}

func TestFindRejectsMalformedBinding(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".corvo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"project_id":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := Find(root); !ok || err == nil {
		t.Fatalf("Find: ok=%v err=%v, want found error", ok, err)
	}
}

func TestFindMalformedBindingDoesNotFallBackToAncestor(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(repo, Binding{ProjectID: "prj_root"}); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(filepath.Join(sub, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, DirName, FileName), []byte(`{"project_id":`), 0o644); err != nil {
		t.Fatal(err)
	}
	binding, path, ok, err := Find(sub)
	if !ok || err == nil || binding.ProjectID != "" {
		t.Fatalf("Find = binding=%+v path=%q ok=%v err=%v, want found error", binding, path, ok, err)
	}
	if path != Path(sub) {
		t.Fatalf("path = %q, want %q", path, Path(sub))
	}
}

func TestFindRejectsUnknownAndNonStringFields(t *testing.T) {
	cases := []string{
		`{"project_id":null}`,
		`{"project_id":123}`,
		`{"project_id":"prj_1","extra":true}`,
		`{"project_id":"prj_1"} trailing`,
		`[]`,
	}
	for _, raw := range cases {
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, DirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(Path(repo), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := Find(repo); !ok || err == nil {
			t.Fatalf("Find(%s) = ok=%v err=%v, want error", raw, ok, err)
		}
	}
}

func TestFindStopsAtRepositoryBoundary(t *testing.T) {
	parent := t.TempDir()
	if _, err := Write(parent, Binding{ProjectID: "prj_parent"}); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(parent, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if binding, path, ok, err := Find(sub); err != nil || ok || binding.ProjectID != "" {
		t.Fatalf("Find(sub) = %+v %q ok=%v err=%v, want none", binding, path, ok, err)
	}
	// A nested repository does not inherit a binding from its outer repository.
	outer := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outer, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(outer, Binding{ProjectID: "prj_outer"}); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(outer, "inner")
	if err := os.MkdirAll(filepath.Join(inner, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if binding, _, ok, err := Find(inner); err != nil || ok || binding.ProjectID != "" {
		t.Fatalf("Find(inner) = %+v ok=%v err=%v, want none", binding, ok, err)
	}
}

func TestFindWithoutGitOnlyInspectsStartDirectory(t *testing.T) {
	parent := t.TempDir()
	if _, err := Write(parent, Binding{ProjectID: "prj_parent"}); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(parent, "unversioned")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if binding, _, ok, err := Find(child); err != nil || ok || binding.ProjectID != "" {
		t.Fatalf("Find(child) = %+v ok=%v err=%v, want none", binding, ok, err)
	}
}

func TestFindRejectsSymlinksAndOversizedBindings(t *testing.T) {
	t.Run("project json symlink", func(t *testing.T) {
		repo := t.TempDir()
		target := filepath.Join(t.TempDir(), "target.json")
		if err := os.WriteFile(target, []byte(`{"project_id":"prj_1"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, DirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, Path(repo)); err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := Find(repo); !ok || err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("Find symlink = ok=%v err=%v, want symlink error", ok, err)
		}
	})
	t.Run("corvo dir symlink", func(t *testing.T) {
		repo := t.TempDir()
		realDir := filepath.Join(t.TempDir(), "real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realDir, FileName), []byte(`{"project_id":"prj_1"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(repo, DirName)); err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := Find(repo); !ok || err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("Find corvo symlink = ok=%v err=%v, want symlink error", ok, err)
		}
	})
	t.Run("oversized", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, DirName), 0o755); err != nil {
			t.Fatal(err)
		}
		raw := append([]byte(`{"project_id":"prj_1"}`), bytes.Repeat([]byte(" "), MaxBindingBytes+1)...)
		if err := os.WriteFile(Path(repo), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := Find(repo); !ok || err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("Find oversized = ok=%v err=%v, want size error", ok, err)
		}
	})
}

func TestWriteRejectsSymlinks(t *testing.T) {
	repo := t.TempDir()
	realDir := filepath.Join(t.TempDir(), "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(repo, DirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(repo, Binding{ProjectID: "prj_1"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Write with .corvo symlink err = %v, want symlink error", err)
	}

	repo2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo2, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(target, []byte(`{"project_id":"old"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path(repo2)); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(repo2, Binding{ProjectID: "prj_1"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Write with project.json symlink err = %v, want symlink error", err)
	}
}

func TestWriteRequiresProjectID(t *testing.T) {
	if _, err := Write(t.TempDir(), Binding{}); err == nil {
		t.Fatal("Write accepted empty project id")
	}
}
