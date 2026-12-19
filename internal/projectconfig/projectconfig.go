// Package projectconfig resolves and persists per-repository Corvo project
// bindings in .corvo/project.json.
package projectconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	DirName  = ".corvo"
	FileName = "project.json"
	// MaxBindingBytes caps a .corvo/project.json file read from disk.
	MaxBindingBytes = 64 << 10
)

// Binding is the repository-local project mapping. It contains no secrets.
type Binding struct {
	ProjectID   string `json:"project_id"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// Path returns the binding path for a repository root.
func Path(root string) string {
	return filepath.Join(root, DirName, FileName)
}

// RepoRoot returns the nearest ancestor containing a .git entry, or the
// absolute start directory when no repository is found.
func RepoRoot(start string) (string, error) {
	abs, err := absDir(start)
	if err != nil {
		return "", err
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		} else if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("projectconfig: stat .git in %s: %w", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
	}
}

// Find walks upward from start and returns the first valid binding. Resolution
// is bounded by the nearest repository root (the closest ancestor containing
// .git); when no repository is found only start itself is inspected. A present
// but malformed binding or a symlinked .corvo/project.json fails closed instead
// of falling back to an ancestor or global configuration.
func Find(start string) (Binding, string, bool, error) {
	abs, err := absDir(start)
	if err != nil {
		return Binding{}, "", false, err
	}
	boundary, err := repoBoundary(abs)
	if err != nil {
		return Binding{}, "", false, err
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		path, binding, found, err := findAt(dir)
		if err != nil {
			return Binding{}, path, true, err
		}
		if found {
			return binding, path, true, nil
		}
		if dir == boundary {
			return Binding{}, "", false, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Binding{}, "", false, nil
		}
	}
}

func repoBoundary(abs string) (string, error) {
	for dir := abs; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		} else if err != nil && !os.IsNotExist(err) && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("projectconfig: stat .git in %s: %w", dir, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
	}
}

func findAt(dir string) (string, Binding, bool, error) {
	corvoDir := filepath.Join(dir, DirName)
	dirInfo, err := os.Lstat(corvoDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", Binding{}, false, nil
		}
		return Path(dir), Binding{}, false, fmt.Errorf("projectconfig: stat %s: %w", corvoDir, err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return Path(dir), Binding{}, false, fmt.Errorf("projectconfig: %s must not be a symlink", corvoDir)
	}
	if !dirInfo.IsDir() {
		return Path(dir), Binding{}, false, fmt.Errorf("projectconfig: %s is not a directory", corvoDir)
	}
	path := filepath.Join(corvoDir, FileName)
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", Binding{}, false, nil
		}
		return path, Binding{}, false, fmt.Errorf("projectconfig: stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return path, Binding{}, false, fmt.Errorf("projectconfig: %s must not be a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return path, Binding{}, false, fmt.Errorf("projectconfig: %s must be a regular file", path)
	}
	if info.Size() > MaxBindingBytes {
		return path, Binding{}, false, fmt.Errorf("projectconfig: %s exceeds %d bytes", path, MaxBindingBytes)
	}
	raw, err := readBounded(path)
	if err != nil {
		return path, Binding{}, false, err
	}
	binding, err := decodeBinding(raw)
	if err != nil {
		return path, Binding{}, false, err
	}
	return path, binding, true, nil
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("projectconfig: open %s: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("projectconfig: stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("projectconfig: %s must be a regular file", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBindingBytes+1))
	if err != nil {
		return nil, fmt.Errorf("projectconfig: read %s: %w", path, err)
	}
	if len(raw) > MaxBindingBytes {
		return nil, fmt.Errorf("projectconfig: %s exceeds %d bytes", path, MaxBindingBytes)
	}
	return raw, nil
}

// Resolve returns the project ID from the nearest binding, or "" when none
// exists.
func Resolve(start string) (string, error) {
	binding, _, ok, err := Find(start)
	if err != nil || !ok {
		return "", err
	}
	return binding.ProjectID, nil
}

// Write atomically writes a binding at root/.corvo/project.json.
func Write(root string, binding Binding) (string, error) {
	abs, err := absDir(root)
	if err != nil {
		return "", err
	}
	binding.ProjectID = strings.TrimSpace(binding.ProjectID)
	binding.WorkspaceID = strings.TrimSpace(binding.WorkspaceID)
	if binding.ProjectID == "" {
		return "", errors.New("projectconfig: project_id is required")
	}
	dir := filepath.Join(abs, DirName)
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("projectconfig: %s must not be a symlink", dir)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("projectconfig: %s is not a directory", dir)
		}
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("projectconfig: create %s: %w", dir, err)
		}
	} else {
		return "", fmt.Errorf("projectconfig: stat %s: %w", dir, err)
	}
	path := Path(abs)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("projectconfig: %s must not be a symlink", path)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("projectconfig: %s must be a regular file", path)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("projectconfig: stat %s: %w", path, err)
	}
	raw, err := json.MarshalIndent(binding, "", "  ")
	if err != nil {
		return "", fmt.Errorf("projectconfig: encode binding: %w", err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".project.json.tmp-*")
	if err != nil {
		return "", fmt.Errorf("projectconfig: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("projectconfig: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("projectconfig: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("projectconfig: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("projectconfig: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("projectconfig: replace binding: %w", err)
	}
	cleanup = false
	return path, nil
}

func absDir(start string) (string, error) {
	start = strings.TrimSpace(start)
	if start == "" {
		var err error
		start, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("projectconfig: get working directory: %w", err)
		}
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("projectconfig: resolve %s: %w", start, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("projectconfig: stat %s: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("projectconfig: %s is not a directory", abs)
	}
	return abs, nil
}

func decodeBinding(raw []byte) (Binding, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var binding Binding
	if err := dec.Decode(&binding); err != nil {
		return Binding{}, fmt.Errorf("projectconfig: decode binding: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return Binding{}, errors.New("projectconfig: decode binding: unexpected trailing data")
		}
		return Binding{}, fmt.Errorf("projectconfig: decode binding: %w", err)
	}
	binding.ProjectID = strings.TrimSpace(binding.ProjectID)
	binding.WorkspaceID = strings.TrimSpace(binding.WorkspaceID)
	if binding.ProjectID == "" {
		return Binding{}, errors.New("projectconfig: binding project_id must not be blank")
	}
	return binding, nil
}
