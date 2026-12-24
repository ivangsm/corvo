package codeintel

import (
	"archive/zip"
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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type languageSpec struct {
	ID         string
	Name       string
	Markers    []string
	Extensions []string
	EnvBin     string
	Command    string
	Args       []string
	Install    func(ctx context.Context, cacheDir string) (string, error)
	Hint       string
}

var languageSpecs = []languageSpec{
	{
		ID: "go", Name: "Go",
		Markers:    []string{"go.mod", "go.work"},
		Extensions: []string{".go"},
		EnvBin:     "CORVO_LSP_GO_BIN", Command: "gopls",
		Install: installGoServer,
		Hint:    "Installs gopls with `go install golang.org/x/tools/gopls@v0.23.0`.",
	},
	{
		ID: "typescript", Name: "TypeScript/JavaScript",
		Markers:    []string{"tsconfig.json", "jsconfig.json", "package.json"},
		Extensions: []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"},
		EnvBin:     "CORVO_LSP_TS_BIN", Command: "typescript-language-server", Args: []string{"--stdio"},
		Install: installTypeScriptServer,
		Hint:    "Installs typescript-language-server and typescript into the Corvo cache with npm.",
	},
	{
		ID: "python", Name: "Python",
		Markers:    []string{"pyproject.toml", "setup.py", "requirements.txt", "Pipfile"},
		Extensions: []string{".py", ".pyi"},
		EnvBin:     "CORVO_LSP_PYTHON_BIN", Command: "pyright-langserver", Args: []string{"--stdio"},
		Install: installPyrightServer,
		Hint:    "Installs pyright into the Corvo cache with npm.",
	},
	{
		ID: "elixir", Name: "Elixir",
		Markers:    []string{"mix.exs"},
		Extensions: []string{".ex", ".exs"},
		EnvBin:     "CORVO_LSP_ELIXIR_BIN", Command: "elixir-ls", Args: []string{"--stdio"},
		Install: installElixirLS,
		Hint:    "Downloads the latest ElixirLS release zip into the Corvo cache.",
	},
	{
		ID: "dart", Name: "Dart",
		Markers:    []string{"pubspec.yaml"},
		Extensions: []string{".dart"},
		EnvBin:     "CORVO_LSP_DART_BIN", Command: "dart", Args: []string{"language-server", "--protocol=lsp"},
		Hint: "Uses the Dart/Flutter SDK (`dart language-server --protocol=lsp`).",
	},
	{
		ID: "rust", Name: "Rust",
		Markers:    []string{"Cargo.toml"},
		Extensions: []string{".rs"},
		EnvBin:     "CORVO_LSP_RUST_BIN", Command: "rust-analyzer",
		Install: installRustAnalyzer,
		Hint:    "Installs rust-analyzer with `rustup component add rust-analyzer`.",
	},
}

func cacheDirFromEnv(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.TrimSpace(getenv("CORVO_LSP_CACHE_DIR")); raw != "" {
		return raw
	}
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "corvo", "lsp")
}

func autoInstallEnabled(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := strings.ToLower(strings.TrimSpace(getenv("CORVO_LSP_AUTO_INSTALL")))
	return raw != "0" && raw != "false" && raw != "no" && raw != "off"
}

func cachedServerPath(cacheDir string, spec *languageSpec) string {
	switch spec.ID {
	case "go":
		return filepath.Join(cacheDir, "bin", "gopls")
	case "typescript":
		return filepath.Join(cacheDir, "npm", "typescript-language-server", "node_modules", ".bin", "typescript-language-server")
	case "python":
		return filepath.Join(cacheDir, "npm", "pyright", "node_modules", ".bin", "pyright-langserver")
	case "elixir":
		return filepath.Join(cacheDir, "elixir-ls", "language_server.sh")
	case "rust":
		return filepath.Join(cacheDir, "bin", "rust-analyzer")
	default:
		return ""
	}
}

func resolveServer(spec *languageSpec, cacheDir string, getenv func(string) string) (string, bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := strings.TrimSpace(getenv(spec.EnvBin)); override != "" {
		if path, err := exec.LookPath(override); err == nil {
			return path, true
		}
		if filepath.IsAbs(override) {
			if info, err := os.Stat(override); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return override, true
			}
		}
	}
	if candidate := cachedServerPath(cacheDir, spec); candidate != "" {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, true
		}
	}
	if path, err := exec.LookPath(spec.Command); err == nil {
		return path, true
	}
	return "", false
}

func ensureServer(ctx context.Context, spec *languageSpec, cacheDir string, getenv func(string) string) (string, error) {
	if path, ok := resolveServer(spec, cacheDir, getenv); ok {
		return path, nil
	}
	if !autoInstallEnabled(getenv) {
		return "", errorf("language_server_missing", "language server for %s is not installed and auto-install is disabled (%s)", spec.Name, spec.Hint)
	}
	if spec.Install == nil {
		return "", errorf("language_server_missing", "language server for %s is not available: %s", spec.Name, spec.Hint)
	}
	if strings.TrimSpace(cacheDir) == "" {
		return "", errorf("install_failed", "LSP cache directory is unavailable; set CORVO_LSP_CACHE_DIR")
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", errorf("install_failed", "create LSP cache dir: %v", err)
	}
	var (
		path string
		err  error
	)
	lockErr := withInstallFileLock(ctx, cacheDir, spec.ID, func() error {
		if existing, ok := resolveServer(spec, cacheDir, getenv); ok {
			path = existing
			return nil
		}
		path, err = spec.Install(ctx, cacheDir)
		return err
	})
	if lockErr != nil {
		return "", errorf("install_failed", "install language server for %s: %v", spec.Name, lockErr)
	}
	if err != nil {
		return "", errorf("install_failed", "install language server for %s: %v", spec.Name, err)
	}
	if path == "" {
		path, _ = resolveServer(spec, cacheDir, getenv)
	}
	if path == "" {
		return "", errorf("install_failed", "language server installer for %s did not produce a binary", spec.Name)
	}
	return path, nil
}

func runInstallCommand(ctx context.Context, name string, args []string, env []string, dir string) (string, error) {
	bin, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s is required but was not found in PATH", name)
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if len(text) > 1200 {
			text = text[len(text)-1200:]
		}
		return text, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, text)
	}
	return strings.TrimSpace(string(out)), nil
}

func installGoServer(ctx context.Context, cacheDir string) (string, error) {
	binDir := filepath.Join(cacheDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", err
	}
	if _, err := runInstallCommand(ctx, "go", []string{"install", "golang.org/x/tools/gopls@v0.23.0"}, []string{"GOBIN=" + binDir}, ""); err != nil {
		return "", err
	}
	return filepath.Join(binDir, "gopls"), nil
}

func installNpmPackage(ctx context.Context, cacheDir, name string, packages ...string) (string, error) {
	prefix := filepath.Join(cacheDir, "npm", name)
	if err := os.MkdirAll(prefix, 0o700); err != nil {
		return "", err
	}
	args := append([]string{"install", "--ignore-scripts", "--prefix", prefix, "--no-audit", "--no-fund", "--loglevel=error"}, packages...)
	if _, err := runInstallCommand(ctx, "npm", args, nil, ""); err != nil {
		return "", err
	}
	return prefix, nil
}

func installTypeScriptServer(ctx context.Context, cacheDir string) (string, error) {
	// Pin verified compatible versions; TypeScript 7+ moved away from the classic
	// tsserver.js layout expected by typescript-language-server.
	prefix, err := installNpmPackage(ctx, cacheDir, "typescript-language-server", "typescript-language-server@6.1.0", "typescript@5.9.3")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(prefix, "node_modules", ".bin", "typescript-language-server")
	if runtime.GOOS == "windows" {
		bin += ".cmd"
	}
	return bin, nil
}

func installPyrightServer(ctx context.Context, cacheDir string) (string, error) {
	prefix, err := installNpmPackage(ctx, cacheDir, "pyright", "pyright")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(prefix, "node_modules", ".bin", "pyright-langserver")
	if runtime.GOOS == "windows" {
		bin += ".cmd"
	}
	return bin, nil
}

func installRustAnalyzer(ctx context.Context, cacheDir string) (string, error) {
	if path, err := exec.LookPath("rustup"); err == nil {
		if _, err := runInstallCommand(ctx, path, []string{"component", "add", "rust-analyzer"}, nil, ""); err != nil {
			return "", err
		}
		if path, err := exec.LookPath("rust-analyzer"); err == nil {
			return path, nil
		}
	}
	return "", errors.New("rust-analyzer not found and rustup is unavailable")
}

func isAllowedGitHubDownloadURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid download URL: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("download URL must use https: %s", raw)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "github.com" || host == "api.github.com" || strings.HasSuffix(host, ".githubusercontent.com") {
		return nil
	}
	return fmt.Errorf("disallowed download host %q", host)
}

func installElixirLS(ctx context.Context, cacheDir string) (string, error) {
	client := &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return isAllowedGitHubDownloadURL(req.URL.String())
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/elixir-lsp/elixir-ls/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "corvo-lsp")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub releases API returned HTTP %d", resp.StatusCode)
	}
	var release struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Digest             string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return "", fmt.Errorf("decode ElixirLS release metadata: %w", err)
	}
	downloadURL := ""
	expectedSHA256 := ""
	for _, asset := range release.Assets {
		name := strings.ToLower(asset.Name)
		if strings.HasPrefix(name, "elixir-ls") && strings.HasSuffix(name, ".zip") && !strings.Contains(name, "no-bundled") {
			downloadURL = asset.BrowserDownloadURL
			if d := strings.TrimSpace(asset.Digest); strings.HasPrefix(strings.ToLower(d), "sha256:") {
				expectedSHA256 = strings.ToLower(strings.TrimPrefix(d[len("sha256:"):], " "))
			}
			break
		}
	}
	if downloadURL == "" {
		return "", errors.New("no elixir-ls zip asset found in latest GitHub release")
	}
	if err := isAllowedGitHubDownloadURL(downloadURL); err != nil {
		return "", err
	}
	archiveReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	archiveReq.Header.Set("User-Agent", "corvo-lsp")
	archiveResp, err := client.Do(archiveReq)
	if err != nil {
		return "", err
	}
	defer archiveResp.Body.Close()
	if archiveResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ElixirLS download returned HTTP %d", archiveResp.StatusCode)
	}
	const maxArchive = 200 << 20
	tmpArchive, err := os.CreateTemp(cacheDir, "elixir-ls-*.zip")
	if err != nil {
		return "", err
	}
	tmpPath := tmpArchive.Name()
	defer os.Remove(tmpPath)
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpArchive, hasher), io.LimitReader(archiveResp.Body, maxArchive+1)); err != nil {
		_ = tmpArchive.Close()
		return "", err
	}
	if err := tmpArchive.Close(); err != nil {
		return "", err
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return "", err
	}
	if info.Size() > maxArchive {
		return "", errors.New("ElixirLS archive exceeds size limit")
	}
	if expectedSHA256 != "" {
		gotSHA256 := hex.EncodeToString(hasher.Sum(nil))
		if gotSHA256 != expectedSHA256 {
			return "", fmt.Errorf("ElixirLS archive SHA-256 mismatch: got %s, want %s", gotSHA256, expectedSHA256)
		}
	}
	target := filepath.Join(cacheDir, "elixir-ls")
	tmpTarget := filepath.Join(cacheDir, fmt.Sprintf("elixir-ls.tmp-%d", time.Now().UnixNano()))
	if err := os.MkdirAll(tmpTarget, 0o700); err != nil {
		return "", err
	}
	if err := extractZip(tmpPath, tmpTarget); err != nil {
		_ = os.RemoveAll(tmpTarget)
		return "", err
	}
	root := tmpTarget
	if entries, err := os.ReadDir(tmpTarget); err == nil && len(entries) == 1 && entries[0].IsDir() {
		root = filepath.Join(tmpTarget, entries[0].Name())
	}
	backup := filepath.Join(cacheDir, fmt.Sprintf("elixir-ls.bak-%d", time.Now().UnixNano()))
	hadTarget := false
	if _, statErr := os.Lstat(target); statErr == nil {
		if err := os.Rename(target, backup); err != nil {
			_ = os.RemoveAll(tmpTarget)
			return "", err
		}
		hadTarget = true
	}
	if err := os.Rename(root, target); err != nil {
		if hadTarget {
			_ = os.Rename(backup, target)
		}
		_ = os.RemoveAll(tmpTarget)
		return "", err
	}
	if hadTarget {
		_ = os.RemoveAll(backup)
	}
	_ = os.RemoveAll(tmpTarget)
	server := filepath.Join(target, "language_server.sh")
	if err := os.Chmod(server, 0o755); err != nil {
		if info, statErr := os.Stat(server); statErr != nil || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("ElixirLS language_server.sh missing or not executable: %w", err)
		}
	}
	return server, nil
}

func extractZip(archivePath, target string) error {
	const (
		maxFileBytes  int64 = 128 << 20
		maxTotalBytes int64 = 512 << 20
	)
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer reader.Close()
	cleanTarget := filepath.Clean(target) + string(os.PathSeparator)
	var totalWritten int64
	for _, file := range reader.File {
		if file.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip entry must not be a symlink: %s", file.Name)
		}
		dest := filepath.Join(target, filepath.FromSlash(file.Name))
		cleanDest := filepath.Clean(dest)
		if !strings.HasPrefix(cleanDest+string(os.PathSeparator), cleanTarget) && cleanDest != filepath.Clean(target) {
			return fmt.Errorf("zip entry escapes target directory: %s", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(cleanDest, 0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(cleanDest), 0o700); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		mode := file.Mode().Perm()
		if mode == 0 {
			mode = 0o600
		}
		dst, err := os.OpenFile(cleanDest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = src.Close()
			return err
		}
		remaining := maxTotalBytes - totalWritten
		if remaining < 0 {
			remaining = 0
		}
		limit := maxFileBytes
		if remaining < limit {
			limit = remaining
		}
		n, copyErr := io.Copy(dst, io.LimitReader(src, limit+1))
		_ = src.Close()
		if closeErr := dst.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return copyErr
		}
		if n > limit {
			_ = os.Remove(cleanDest)
			return fmt.Errorf("zip entry %s exceeds extracted size limit", file.Name)
		}
		totalWritten += n
	}
	return nil
}
