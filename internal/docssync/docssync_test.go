package docssync

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func TestKeyForPathMapping(t *testing.T) {
	cases := []struct {
		rel  string
		want string
		ok   bool
	}{
		{"docs/guide.md", "docs/guide", true},
		{"birdple/docs/cloudflare-cache.md", "docs/birdple/docs/cloudflare-cache", true},
		{"jay/site/src/content/docs/guides/cli.md", "docs/jay/site/src/content/docs/guides/cli", true},
		{"CLAUDE.md", "rules/CLAUDE", true},
		{"magpie/AGENTS.md", "rules/magpie/AGENTS", true},
		{"vitrine/docs/AGENTS.md", "rules/vitrine/docs/AGENTS", true},
		{".agents/rules/workflow.md", "rules/workflow", true},
		{"service/.cursor/rules/style.mdc", "rules/service/style", true},
		{"pan/README.md", "egm/pan/README", true},
		{"README.md", "egm/README", true},
		{".egm/spec.md", "egm/spec", true},
		{".serena/memories/project_x.md", "serena/project_x", true},
		{"service/.serena/memories/note.md", "serena/service/note", true},
		{"PRODUCT.md", "root/PRODUCT", true},
		{"CHANGELOG.mdc", "root/CHANGELOG", true},
		{"TODO.md", "", false},
		{"docs/TODO.md", "", false},
		{"notes.txt", "", false},
		{"service/notes.md", "", false},
	}
	for _, tc := range cases {
		got, ok := KeyForPath(tc.rel)
		if ok != tc.ok || got != tc.want {
			t.Errorf("KeyForPath(%q) = (%q, %v), want (%q, %v)", tc.rel, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDiscoverMappingExclusionsAndDedupe(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"README.md":                        "root readme\n",
		"CLAUDE.md":                        "root rules\n",
		"PRODUCT.md":                       "product\n",
		"CHANGELOG.mdc":                    "changelog\n",
		"docs/guide.md":                    "guide\n",
		"birdple/docs/cloudflare-cache.md": "cache\n",
		"jay/site/src/content/docs/guides/cli.md":  "cli docs\n",
		"magpie/CLAUDE.md":                         "magpie rules\n",
		"magpie/AGENTS.md":                         "magpie agents mirror\n",
		"vitrine/docs/AGENTS.md":                   "vitrine agents\n",
		".agents/rules/workflow.md":                "workflow\n",
		"service/.cursor/rules/style.mdc":          "style\n",
		".serena/memories/project_x.md":            "serena memory\n",
		"pan/README.md":                            "pan readme\n",
		".egm/spec.md":                             "egm spec\n",
		"birdple-api/docs/imagenes.md":             "same image doc\n",
		"birdple-api-hf-security/docs/imagenes.md": "same image doc\n",
		"svc/CLAUDE.md":                            "same rules\n",
		"svc/AGENTS.md":                            "same rules\n",
		"svc/GEMINI.md":                            "same rules\n",
		"TODO.md":                                  "todo\n",
		"docs/TODO.md":                             "todo docs\n",
		"notes.txt":                                "not markdown\n",
		".hidden.md":                               "hidden file\n",
		".git/docs/ignored.md":                     "git\n",
		".github/README.md":                        "github\n",
		".claude/rules/ignored.md":                 "claude\n",
		".agents/skills/ignored.md":                "skills\n",
		".agents/README.md":                        "agents readme\n",
		".hidden/README.md":                        "hidden dir\n",
		".archiva/.cache/ignored.md":               "cache\n",
		"node_modules/pkg/README.md":               "node modules\n",
		"dist/README.md":                           "dist\n",
		"build/README.md":                          "build\n",
		"target/README.md":                         "target\n",
		".next/README.md":                          "next\n",
		".nuxt/README.md":                          "nuxt\n",
		".venv/README.md":                          "venv\n",
		"venv/README.md":                           "venv2\n",
		"__pycache__/README.md":                    "pycache\n",
		"bin/README.md":                            "bin\n",
		"coverage/README.md":                       "coverage\n",
		".worktrees/x/README.md":                   "worktrees\n",
		"Pods/README.md":                           "pods\n",
		"deps/README.md":                           "deps\n",
		".dart_tool/README.md":                     "dart\n",
		"test-results/README.md":                   "results\n",
		".bun-cache/README.md":                     "bun\n",
		".npm-cache/README.md":                     "npm\n",
		"wt-feature/README.md":                     "worktree\n",
		"service/wt-nested/README.md":              "nested worktree name\n",
	}
	for rel, content := range files {
		writeTestFile(t, root, rel, content)
	}

	first, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	second, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover second: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Discover is not deterministic")
	}

	keysByPath := map[string]string{}
	for _, f := range first.Files {
		keysByPath[f.Path] = f.Key
	}
	wantCanonical := map[string]string{
		"README.md":                        "egm/README",
		"CLAUDE.md":                        "rules/CLAUDE",
		"PRODUCT.md":                       "root/PRODUCT",
		"CHANGELOG.mdc":                    "root/CHANGELOG",
		"docs/guide.md":                    "docs/guide",
		"birdple/docs/cloudflare-cache.md": "docs/birdple/docs/cloudflare-cache",
		"jay/site/src/content/docs/guides/cli.md": "docs/jay/site/src/content/docs/guides/cli",
		"magpie/CLAUDE.md":                        "rules/magpie/CLAUDE",
		"magpie/AGENTS.md":                        "rules/magpie/AGENTS",
		"vitrine/docs/AGENTS.md":                  "rules/vitrine/docs/AGENTS",
		".agents/rules/workflow.md":               "rules/workflow",
		"service/.cursor/rules/style.mdc":         "rules/service/style",
		".serena/memories/project_x.md":           "serena/project_x",
		"pan/README.md":                           "egm/pan/README",
		".egm/spec.md":                            "egm/spec",
		"birdple-api/docs/imagenes.md":            "docs/birdple-api/docs/imagenes",
		"svc/CLAUDE.md":                           "rules/svc/CLAUDE",
		"service/wt-nested/README.md":             "egm/service/wt-nested/README",
	}
	if !reflect.DeepEqual(keysByPath, wantCanonical) {
		t.Fatalf("canonical files mismatch\n got: %#v\nwant: %#v", keysByPath, wantCanonical)
	}
	if first.Total != 21 {
		t.Fatalf("Total = %d, want 21", first.Total)
	}

	wantDups := []Duplicate{
		{
			Path:          "birdple-api-hf-security/docs/imagenes.md",
			Key:           "docs/birdple-api-hf-security/docs/imagenes",
			CanonicalPath: "birdple-api/docs/imagenes.md",
			CanonicalKey:  "docs/birdple-api/docs/imagenes",
			Digest:        sha256Hex("same image doc\n"),
		},
		{
			Path:          "svc/AGENTS.md",
			Key:           "rules/svc/AGENTS",
			CanonicalPath: "svc/CLAUDE.md",
			CanonicalKey:  "rules/svc/CLAUDE",
			Digest:        sha256Hex("same rules\n"),
		},
		{
			Path:          "svc/GEMINI.md",
			Key:           "rules/svc/GEMINI",
			CanonicalPath: "svc/CLAUDE.md",
			CanonicalKey:  "rules/svc/CLAUDE",
			Digest:        sha256Hex("same rules\n"),
		},
	}
	if !reflect.DeepEqual(first.Duplicates, wantDups) {
		t.Fatalf("duplicates mismatch\n got: %#v\nwant: %#v", first.Duplicates, wantDups)
	}
}

func TestDiscoverDefaultsToCWD(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/from_cwd.md", "cwd\n")
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	}()
	disc, err := Discover("")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(disc.Files) != 1 || disc.Files[0].Key != "docs/from_cwd" {
		t.Fatalf("files = %#v, want docs/from_cwd", disc.Files)
	}
}

func TestKeyForPathAllDocsRootsPreserveServicePrefix(t *testing.T) {
	got, ok := KeyForPath("services/a/docs/b/README.md")
	if !ok || got != "docs/services/a/docs/b/README" {
		t.Fatalf("KeyForPath = (%q,%v), want docs/services/a/docs/b/README", got, ok)
	}
}

func TestDiscoverRejectsConflictingKeysWithDifferentContent(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "docs/x/docs/y.md", "first content\n")
	writeTestFile(t, root, "x/docs/y.md", "second content\n")
	if _, err := Discover(root); err == nil {
		t.Fatal("Discover succeeded for two files mapping to the same key with different content")
	} else if !strings.Contains(err.Error(), `key "docs/x/docs/y"`) {
		t.Fatalf("Discover error = %q, want key collision message", err.Error())
	}
}
