// Package docssync discovers local Markdown/MDC documentation, maps it to Corvo
// memory keys compatible with the birdple-v2 corpus, detects drift against a
// project's memory manifest, and optionally applies updates.
//
// Mapping (relative slash path, file extension removed):
//   - docs/<rel> for top-level docs/... files (the leading docs/ is stripped)
//     and for any */docs/... path, preserving the service prefix
//     (e.g. birdple/docs/cloudflare-cache.md -> docs/birdple/docs/cloudflare-cache).
//   - rules/<rel> for AGENTS.md, CLAUDE.md and GEMINI.md (directory/service
//     prefix preserved) and for files under .agents/rules or .cursor/rules.
//   - serena/<rel> for files under .serena/memories (memories/ is stripped).
//   - egm/<rel> for README files and Markdown under .egm.
//   - root/<name> for top-level Markdown files.
//
// TODO.md is ignored.
//
// Discovery excludes noise directories: .git, node_modules, dist, build,
// target, .next, .nuxt, .venv, venv, __pycache__, bin, coverage, .worktrees,
// .archiva/.cache, Pods, deps, .dart_tool, test-results, .bun-cache,
// .npm-cache, and top-level wt-* worktrees. Hidden directories are excluded
// except .serena, .agents/rules, .cursor/rules and .egm; hidden files are
// ignored.
//
// Identical content is deduplicated by SHA-256. The canonical file is chosen
// deterministically: prefer a path without hf-security, then CLAUDE.md over
// AGENTS.md/GEMINI.md, then lexicographic path order. Non-canonical mirrors
// are reported and never uploaded.
package docssync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ivangsm/corvo/internal/client"
)

const manifestPageLimit = 200

var excludedDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"dist":         {},
	"build":        {},
	"target":       {},
	".next":        {},
	".nuxt":        {},
	".venv":        {},
	"venv":         {},
	"__pycache__":  {},
	"bin":          {},
	"coverage":     {},
	".worktrees":   {},
	"Pods":         {},
	"deps":         {},
	".dart_tool":   {},
	"test-results": {},
	".bun-cache":   {},
	".npm-cache":   {},
}

// Options configures a sync run.
type Options struct {
	ProjectID string
	Root      string
	Apply     bool
}

// File is one canonical local documentation file scheduled for comparison.
type File struct {
	Path    string `json:"path"`
	Key     string `json:"key"`
	Digest  string `json:"digest"`
	Content string `json:"-"`
}

// Duplicate is an omitted mirror of a canonical file with identical content.
type Duplicate struct {
	Path          string `json:"path"`
	Key           string `json:"key"`
	CanonicalPath string `json:"canonical_path"`
	CanonicalKey  string `json:"canonical_key"`
	Digest        string `json:"digest"`
}

// Discovery is the deterministic result of scanning a documentation root.
type Discovery struct {
	Total      int         `json:"total"`
	Files      []File      `json:"files"`
	Duplicates []Duplicate `json:"duplicates"`
}

// Change describes one local file and its desired memory key/digest.
type Change struct {
	Key    string `json:"key"`
	Path   string `json:"path"`
	Digest string `json:"digest"`

	parentHash string
}

// Stale is a remote memory key with no matching local source file. It is only
// reported; docssync never archives or deletes it.
type Stale struct {
	Key      string `json:"key"`
	Digest   string `json:"digest,omitempty"`
	Revision int    `json:"revision,omitempty"`
	HeadHash string `json:"head_hash,omitempty"`
}

// AppliedChange records one successful create or update made with Apply.
type AppliedChange struct {
	Key    string `json:"key"`
	Path   string `json:"path"`
	Action string `json:"action"`
	Status int    `json:"status,omitempty"`
}

// Summary contains compact counts for a sync report.
type Summary struct {
	Discovered     int `json:"discovered"`
	Canonical      int `json:"canonical"`
	New            int `json:"new"`
	Changed        int `json:"changed"`
	Unchanged      int `json:"unchanged"`
	StaleOrMissing int `json:"stale_or_missing"`
	Duplicates     int `json:"duplicates"`
	Applied        int `json:"applied"`
}

// Report is the machine-readable result of Sync.
type Report struct {
	Mode           string          `json:"mode"`
	Root           string          `json:"root"`
	Summary        Summary         `json:"summary"`
	New            []Change        `json:"new"`
	Changed        []Change        `json:"changed"`
	Unchanged      []Change        `json:"unchanged"`
	StaleOrMissing []Stale         `json:"stale_or_missing"`
	Duplicates     []Duplicate     `json:"duplicates"`
	Applied        []AppliedChange `json:"applied"`
}

type manifestEntry struct {
	Key       string `json:"key"`
	Digest    string `json:"digest"`
	Revision  int    `json:"revision"`
	HeadHash  string `json:"head_hash"`
	UpdatedAt string `json:"updated_at"`
}

type manifestPage struct {
	Memories   []manifestEntry `json:"memories"`
	Limit      int             `json:"limit"`
	Offset     int             `json:"offset"`
	Truncated  bool            `json:"truncated"`
	NextOffset *int            `json:"next_offset"`
}

type remoteMemory struct {
	Key      string `json:"key"`
	Content  string `json:"content"`
	Digest   string `json:"digest"`
	HeadHash string `json:"head_hash"`
	Revision int    `json:"revision"`
	Archived bool   `json:"archived"`
}

// Discover scans root (default current working directory when blank) for
// Markdown and MDC files, maps them to memory keys, and deduplicates identical
// content.
func Discover(root string) (Discovery, error) {
	resolved, err := resolveRoot(root)
	if err != nil {
		return Discovery{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return Discovery{}, fmt.Errorf("docssync: root %q: %w", resolved, err)
	}
	if !info.IsDir() {
		return Discovery{}, fmt.Errorf("docssync: root %q is not a directory", resolved)
	}

	var raw []File
	if err := walkDir(resolved, "", &raw); err != nil {
		return Discovery{}, err
	}
	files, duplicates := dedupe(raw)
	byKey := make(map[string]File, len(files))
	for _, file := range files {
		if existing, ok := byKey[file.Key]; ok && existing.Digest != file.Digest {
			return Discovery{}, fmt.Errorf("docssync: key %q maps to multiple files with different content: %s and %s",
				file.Key, existing.Path, file.Path)
		}
		byKey[file.Key] = file
	}
	return Discovery{
		Total:      len(raw),
		Files:      files,
		Duplicates: duplicates,
	}, nil
}

func resolveRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("docssync: resolve current directory: %w", err)
		}
		root = cwd
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("docssync: resolve root %q: %w", root, err)
	}
	return abs, nil
}

func walkDir(root, relDir string, out *[]File) error {
	dir := filepath.Join(root, filepath.FromSlash(relDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("docssync: read directory %q: %w", relDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		rel := name
		if relDir != "" {
			rel = relDir + "/" + name
		}
		full := filepath.Join(root, filepath.FromSlash(rel))

		if entry.IsDir() {
			if shouldSkipDir(relDir, name) {
				continue
			}
			if err := walkDir(root, rel, out); err != nil {
				return err
			}
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(full)
			if err != nil || info.IsDir() || !info.Mode().IsRegular() {
				continue
			}
		} else if !entry.Type().IsRegular() {
			continue
		}
		if relDir != "" {
			parent := path.Base(relDir)
			if (parent == ".agents" || parent == ".cursor") && name != "rules" {
				continue
			}
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		key, ok := KeyForPath(rel)
		if !ok {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return fmt.Errorf("docssync: read %q: %w", rel, err)
		}
		sum := sha256.Sum256(raw)
		*out = append(*out, File{
			Path:    rel,
			Key:     key,
			Digest:  hex.EncodeToString(sum[:]),
			Content: string(raw),
		})
	}
	return nil
}

func shouldSkipDir(relDir, name string) bool {
	fullRel := name
	if relDir != "" {
		fullRel = relDir + "/" + name
	}
	if _, excluded := excludedDirs[name]; excluded {
		return true
	}
	if relDir == "" && (strings.HasPrefix(name, "wt-") || strings.HasSuffix(name, "-hf-security")) {
		return true
	}
	if fullRel == ".archiva/.cache" || strings.HasSuffix(fullRel, "/.archiva/.cache") {
		return true
	}
	if relDir != "" {
		parent := path.Base(relDir)
		if (parent == ".agents" || parent == ".cursor") && name != "rules" {
			return true
		}
	}
	if strings.HasPrefix(name, ".") {
		switch name {
		case ".serena", ".egm", ".agents", ".cursor":
			return false
		default:
			return true
		}
	}
	return false
}

// KeyForPath maps a relative documentation path to its Corvo memory key. It
// returns false for unsupported paths and TODO.md.
func KeyForPath(rel string) (string, bool) {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" || rel == "." || strings.HasPrefix(rel, "/") {
		return "", false
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	rel = clean
	base := path.Base(rel)
	if strings.EqualFold(base, "TODO.md") {
		return "", false
	}
	ext := path.Ext(base)
	switch strings.ToLower(ext) {
	case ".md", ".mdc":
	default:
		return "", false
	}
	noExt := strings.TrimSuffix(rel, ext)

	if key, ok := ruleDirKey(noExt); ok {
		return key, true
	}
	stem := path.Base(noExt)
	switch strings.ToUpper(stem) {
	case "AGENTS", "CLAUDE", "GEMINI":
		return "rules/" + noExt, true
	}
	if key, ok := serenaKey(noExt); ok {
		return key, true
	}
	if key, ok := egmDirKey(noExt); ok {
		return key, true
	}
	if strings.HasPrefix(noExt, "docs/") {
		return "docs/" + strings.TrimPrefix(noExt, "docs/"), true
	}
	if strings.Contains(noExt, "/docs/") {
		return "docs/" + noExt, true
	}
	if strings.EqualFold(stem, "README") {
		return "egm/" + noExt, true
	}
	if !strings.Contains(noExt, "/") {
		return "root/" + noExt, true
	}
	return "", false
}

func ruleDirKey(noExt string) (string, bool) {
	parts := strings.Split(noExt, "/")
	for i := 0; i+1 < len(parts); i++ {
		if (parts[i] == ".agents" || parts[i] == ".cursor") && parts[i+1] == "rules" {
			rest := parts[i+2:]
			if len(rest) == 0 {
				return "", false
			}
			full := make([]string, 0, i+len(rest))
			full = append(full, parts[:i]...)
			full = append(full, rest...)
			return "rules/" + strings.Join(full, "/"), true
		}
	}
	return "", false
}

func serenaKey(noExt string) (string, bool) {
	parts := strings.Split(noExt, "/")
	for i := 0; i < len(parts); i++ {
		if parts[i] != ".serena" {
			continue
		}
		prefix := parts[:i]
		rest := parts[i+1:]
		if len(rest) > 0 && rest[0] == "memories" {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			return "", false
		}
		full := make([]string, 0, len(prefix)+len(rest))
		full = append(full, prefix...)
		full = append(full, rest...)
		return "serena/" + strings.Join(full, "/"), true
	}
	return "", false
}

func egmDirKey(noExt string) (string, bool) {
	parts := strings.Split(noExt, "/")
	for i := 0; i < len(parts); i++ {
		if parts[i] != ".egm" {
			continue
		}
		prefix := parts[:i]
		rest := parts[i+1:]
		if len(rest) == 0 {
			return "", false
		}
		full := make([]string, 0, len(prefix)+len(rest))
		full = append(full, prefix...)
		full = append(full, rest...)
		return "egm/" + strings.Join(full, "/"), true
	}
	return "", false
}

func dedupe(files []File) ([]File, []Duplicate) {
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	groups := make(map[string][]File)
	for _, f := range files {
		groups[f.Digest] = append(groups[f.Digest], f)
	}
	canonical := make([]File, 0, len(groups))
	duplicates := make([]Duplicate, 0)
	for _, group := range groups {
		sort.Slice(group, func(i, j int) bool { return canonicalLess(group[i], group[j]) })
		chosen := group[0]
		canonical = append(canonical, chosen)
		for _, mirror := range group[1:] {
			duplicates = append(duplicates, Duplicate{
				Path:          mirror.Path,
				Key:           mirror.Key,
				CanonicalPath: chosen.Path,
				CanonicalKey:  chosen.Key,
				Digest:        mirror.Digest,
			})
		}
	}
	sort.Slice(canonical, func(i, j int) bool {
		if canonical[i].Key != canonical[j].Key {
			return canonical[i].Key < canonical[j].Key
		}
		return canonical[i].Path < canonical[j].Path
	})
	sort.Slice(duplicates, func(i, j int) bool {
		if duplicates[i].Path != duplicates[j].Path {
			return duplicates[i].Path < duplicates[j].Path
		}
		return duplicates[i].Key < duplicates[j].Key
	})
	return canonical, duplicates
}

func canonicalLess(a, b File) bool {
	aHF := strings.Contains(strings.ToLower(a.Path), "hf-security")
	bHF := strings.Contains(strings.ToLower(b.Path), "hf-security")
	if aHF != bHF {
		return !aHF
	}
	aClaude := strings.EqualFold(path.Base(a.Path), "CLAUDE.md")
	bClaude := strings.EqualFold(path.Base(b.Path), "CLAUDE.md")
	if aClaude != bClaude {
		return aClaude
	}
	return a.Path < b.Path
}

// Sync discovers local docs under opts.Root, compares them with the Corvo
// project manifest, and optionally creates/updates changed memories. It never
// archives or deletes stale memories.
func Sync(ctx context.Context, cl *client.Client, opts Options) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cl == nil {
		return Report{}, errors.New("docssync: client is required")
	}
	projectID := strings.TrimSpace(opts.ProjectID)
	if projectID == "" {
		return Report{}, errors.New("docssync: project ID is required")
	}
	root, err := resolveRoot(opts.Root)
	if err != nil {
		return Report{}, err
	}
	disc, err := Discover(root)
	if err != nil {
		return Report{}, err
	}

	manifest, err := listMemories(ctx, cl, projectID)
	if err != nil {
		return Report{}, err
	}
	manifestByKey := make(map[string]manifestEntry, len(manifest))
	for _, entry := range manifest {
		manifestByKey[entry.Key] = entry
	}

	mode := "dry-run"
	if opts.Apply {
		mode = "apply"
	}
	report := Report{
		Mode:           mode,
		Root:           root,
		New:            make([]Change, 0),
		Changed:        make([]Change, 0),
		Unchanged:      make([]Change, 0),
		StaleOrMissing: make([]Stale, 0),
		Duplicates:     append(make([]Duplicate, 0, len(disc.Duplicates)), disc.Duplicates...),
		Applied:        make([]AppliedChange, 0),
	}

	canonicalByKey := make(map[string]File, len(disc.Files))
	sourceKeys := make(map[string]struct{}, len(disc.Files)+len(disc.Duplicates))
	for _, file := range disc.Files {
		canonicalByKey[file.Key] = file
		sourceKeys[file.Key] = struct{}{}
	}
	for _, dup := range disc.Duplicates {
		sourceKeys[dup.Key] = struct{}{}
	}

	for _, file := range disc.Files {
		entry, exists := manifestByKey[file.Key]
		if !exists {
			report.New = append(report.New, Change{Key: file.Key, Path: file.Path, Digest: file.Digest})
			continue
		}
		if entry.Digest == file.Digest {
			report.Unchanged = append(report.Unchanged, Change{Key: file.Key, Path: file.Path, Digest: file.Digest})
			continue
		}
		remote, err := getMemory(ctx, cl, projectID, file.Key)
		if err != nil {
			return report, fmt.Errorf("docssync: verify %q: %w", file.Key, err)
		}
		if sha256Hex(remote.Content) == file.Digest {
			report.Unchanged = append(report.Unchanged, Change{Key: file.Key, Path: file.Path, Digest: file.Digest})
			continue
		}
		parentHash := remote.HeadHash
		if parentHash == "" {
			parentHash = entry.HeadHash
		}
		report.Changed = append(report.Changed, Change{
			Key:        file.Key,
			Path:       file.Path,
			Digest:     file.Digest,
			parentHash: parentHash,
		})
	}

	for _, entry := range manifest {
		if _, local := sourceKeys[entry.Key]; local {
			continue
		}
		report.StaleOrMissing = append(report.StaleOrMissing, Stale{
			Key:      entry.Key,
			Digest:   entry.Digest,
			Revision: entry.Revision,
			HeadHash: entry.HeadHash,
		})
	}
	sort.Slice(report.New, func(i, j int) bool { return report.New[i].Key < report.New[j].Key })
	sort.Slice(report.Changed, func(i, j int) bool { return report.Changed[i].Key < report.Changed[j].Key })
	sort.Slice(report.Unchanged, func(i, j int) bool { return report.Unchanged[i].Key < report.Unchanged[j].Key })
	sort.Slice(report.StaleOrMissing, func(i, j int) bool {
		return report.StaleOrMissing[i].Key < report.StaleOrMissing[j].Key
	})

	report.Summary = Summary{
		Discovered:     disc.Total,
		Canonical:      len(disc.Files),
		New:            len(report.New),
		Changed:        len(report.Changed),
		Unchanged:      len(report.Unchanged),
		StaleOrMissing: len(report.StaleOrMissing),
		Duplicates:     len(report.Duplicates),
	}

	if opts.Apply {
		for _, change := range report.New {
			file := canonicalByKey[change.Key]
			body := map[string]any{
				"key":            file.Key,
				"content":        file.Content,
				"rationale":      "docs sync from " + file.Path,
				"digest":         file.Digest,
				"skip_redaction": true,
			}
			status, _, err := cl.StoreMemory(ctx, projectID, body)
			if err != nil {
				return report, applyError(file, "create", err)
			}
			report.Applied = append(report.Applied, AppliedChange{
				Key: file.Key, Path: file.Path, Action: "create", Status: status,
			})
			report.Summary.Applied = len(report.Applied)
		}
		for _, change := range report.Changed {
			if strings.TrimSpace(change.parentHash) == "" {
				return report, fmt.Errorf("docssync: update %q: missing head_hash for expected_parent_hash", change.Key)
			}
			file := canonicalByKey[change.Key]
			body := map[string]any{
				"key":                  file.Key,
				"content":              file.Content,
				"rationale":            "docs sync from " + file.Path,
				"digest":               file.Digest,
				"skip_redaction":       true,
				"expected_parent_hash": change.parentHash,
			}
			status, _, err := cl.StoreMemory(ctx, projectID, body)
			if err != nil {
				return report, applyError(file, "update", err)
			}
			report.Applied = append(report.Applied, AppliedChange{
				Key: file.Key, Path: file.Path, Action: "update", Status: status,
			})
			report.Summary.Applied = len(report.Applied)
		}
	}
	return report, nil
}

func applyError(file File, action string, err error) error {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return fmt.Errorf("docssync: %s %q forbidden (HTTP 403): skip_redaction requires an administrative human principal (owner or admin): %w", action, file.Key, err)
	}
	return fmt.Errorf("docssync: %s %q: %w", action, file.Key, err)
}

func listMemories(ctx context.Context, cl *client.Client, projectID string) ([]manifestEntry, error) {
	path := "/v1/projects/" + url.PathEscape(projectID) + "/memories"
	offset := 0
	out := make([]manifestEntry, 0)
	for {
		params := url.Values{}
		params.Set("limit", strconv.Itoa(manifestPageLimit))
		params.Set("offset", strconv.Itoa(offset))
		raw, err := cl.GetPage(ctx, path, params)
		if err != nil {
			return nil, fmt.Errorf("docssync: list memories: %w", err)
		}
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("docssync: encode memories page: %w", err)
		}
		var page manifestPage
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, fmt.Errorf("docssync: decode memories page: %w", err)
		}
		if len(page.Memories) == 0 {
			break
		}
		out = append(out, page.Memories...)

		next := -1
		if page.NextOffset != nil {
			next = *page.NextOffset
		}
		switch {
		case page.Truncated:
			if next <= offset {
				next = offset + len(page.Memories)
			}
		case next > offset:
			// Trust explicit next_offset even when truncated is omitted.
		case page.Limit == 0 && len(page.Memories) >= manifestPageLimit:
			next = offset + len(page.Memories)
		default:
			next = -1
		}
		if next < 0 {
			break
		}
		if next <= offset {
			return nil, fmt.Errorf("docssync: memories pagination did not advance at offset %d", offset)
		}
		offset = next
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func getMemory(ctx context.Context, cl *client.Client, projectID, key string) (remoteMemory, error) {
	raw, err := cl.GetMemory(ctx, projectID, key)
	if err != nil {
		return remoteMemory{}, err
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return remoteMemory{}, fmt.Errorf("encode memory response: %w", err)
	}
	var memory remoteMemory
	if err := json.Unmarshal(data, &memory); err != nil {
		return remoteMemory{}, fmt.Errorf("decode memory response: %w", err)
	}
	return memory, nil
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// FormatText renders a concise human-readable sync report.
func FormatText(report Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "docs sync mode=%s root=%s\n", report.Mode, report.Root)
	s := report.Summary
	fmt.Fprintf(&b, "discovered=%d canonical=%d new=%d changed=%d unchanged=%d stale_or_missing=%d duplicates=%d applied=%d\n",
		s.Discovered, s.Canonical, s.New, s.Changed, s.Unchanged, s.StaleOrMissing, s.Duplicates, s.Applied)
	if len(report.New) > 0 {
		b.WriteString("new:\n")
		for _, change := range report.New {
			fmt.Fprintf(&b, "  %s <- %s (%s)\n", change.Key, change.Path, change.Digest)
		}
	}
	if len(report.Changed) > 0 {
		b.WriteString("changed:\n")
		for _, change := range report.Changed {
			fmt.Fprintf(&b, "  %s <- %s (%s)\n", change.Key, change.Path, change.Digest)
		}
	}
	if len(report.StaleOrMissing) > 0 {
		b.WriteString("stale_or_missing:\n")
		for _, stale := range report.StaleOrMissing {
			fmt.Fprintf(&b, "  %s (revision=%d digest=%s)\n", stale.Key, stale.Revision, stale.Digest)
		}
	}
	if len(report.Duplicates) > 0 {
		b.WriteString("duplicates:\n")
		for _, dup := range report.Duplicates {
			fmt.Fprintf(&b, "  %s (%s) -> %s (%s)\n", dup.Path, dup.Key, dup.CanonicalPath, dup.CanonicalKey)
		}
	}
	if len(report.Applied) > 0 {
		b.WriteString("applied:\n")
		for _, applied := range report.Applied {
			fmt.Fprintf(&b, "  %s %s <- %s (status=%d)\n", applied.Action, applied.Key, applied.Path, applied.Status)
		}
	}
	return b.String()
}

// WriteText writes FormatText to w.
func WriteText(w io.Writer, report Report) error {
	_, err := io.WriteString(w, FormatText(report))
	return err
}
