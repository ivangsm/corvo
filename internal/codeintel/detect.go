package codeintel

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxDetectDepth = 4

var skippedDetectDirs = map[string]bool{
	".git": true, "node_modules": true, ".serena": true, ".venv": true, "venv": true,
	"dist": true, "build": true, ".dart_tool": true, ".next": true, "target": true,
	".worktrees": true, ".idea": true, ".vscode": true, "vendor": true,
	".bun-cache": true, ".npm-cache": true, ".gopath": true,
	"deps": true, "_build": true, "coverage": true,
	"worktrees": true, ".ds-sync": true,
}

func shouldSkipDetectDir(name string) bool {
	if skippedDetectDirs[name] {
		return true
	}
	return strings.HasPrefix(name, "wt-")
}

// Detect scans root for supported language workspace markers. It returns
// deterministic results ordered by language and root.
func Detect(root string) ([]Detection, error) {
	abs, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return nil, errorf("invalid_path", "resolve path: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, errorf("invalid_path", "stat %s: %v", abs, err)
	}
	if !info.IsDir() {
		return nil, errorf("invalid_path", "%s is not a directory", abs)
	}
	found := map[string]Detection{}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		for _, spec := range languageSpecs {
			if marker, ok := findMarker(dir, spec.Markers); ok {
				key := spec.ID + "|" + dir
				if _, exists := found[key]; !exists {
					found[key] = Detection{Language: spec.ID, Name: spec.Name, Root: dir, Marker: marker}
				}
			}
		}
		if depth >= maxDetectDepth {
			return
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() || shouldSkipDetectDir(entry.Name()) {
				continue
			}
			// Avoid following directory symlinks.
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			walk(filepath.Join(dir, entry.Name()), depth+1)
		}
	}
	walk(abs, 0)
	out := make([]Detection, 0, len(found))
	for _, det := range found {
		out = append(out, det)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Language != out[j].Language {
			return out[i].Language < out[j].Language
		}
		return out[i].Root < out[j].Root
	})
	return out, nil
}

func findMarker(dir string, markers []string) (string, bool) {
	for _, marker := range markers {
		path := filepath.Join(dir, marker)
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return marker, true
		}
	}
	return "", false
}

func languageForFile(file string) *languageSpec {
	ext := strings.ToLower(filepath.Ext(file))
	for i := range languageSpecs {
		spec := &languageSpecs[i]
		for _, supported := range spec.Extensions {
			if ext == supported {
				return spec
			}
		}
	}
	return nil
}

func languageByID(id string) *languageSpec {
	id = normalizeLanguage(id)
	for i := range languageSpecs {
		if languageSpecs[i].ID == id {
			return &languageSpecs[i]
		}
	}
	return nil
}

func lspLanguageID(spec *languageSpec, file string) string {
	switch spec.ID {
	case "typescript":
		switch strings.ToLower(filepath.Ext(file)) {
		case ".js", ".jsx", ".mjs", ".cjs":
			return "javascript"
		default:
			return "typescript"
		}
	case "python":
		return "python"
	default:
		return spec.ID
	}
}

func findRepoRoot(start string) string {
	abs, err := filepath.Abs(start)
	if err != nil {
		return start
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
	}
}

// resolveFileRoot finds the nearest ancestor of file containing one of the
// language markers, bounded by the nearest repository root.
func resolveFileRoot(file string, spec *languageSpec) string {
	abs, err := filepath.Abs(file)
	if err != nil {
		return filepath.Dir(file)
	}
	boundary := findRepoRoot(filepath.Dir(abs))
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if _, ok := findMarker(dir, spec.Markers); ok {
			return dir
		}
		if dir == boundary {
			return absOr(dir, filepath.Dir(abs))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return absOr(dir, filepath.Dir(abs))
		}
	}
}

func absOr(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}
