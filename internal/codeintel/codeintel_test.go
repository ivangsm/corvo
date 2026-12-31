package codeintel

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFakeMessage(w io.Writer, msg any) {
	body, _ := json.Marshal(msg)
	_, _ = w.Write([]byte("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + string(body)))
}

func TestFakeLSPHelper(t *testing.T) {
	if os.Getenv("CORVO_FAKE_LSP") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	currentURI := ""
	for {
		body, err := readRPCMessage(reader)
		if err != nil {
			os.Exit(0)
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		if msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "initialize":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": map[string]any{"capabilities": map[string]any{
					"documentSymbolProvider": true, "workspaceSymbolProvider": true,
					"referencesProvider": true, "definitionProvider": true, "hoverProvider": true,
				}},
			})
		case "initialized":
		case "textDocument/didOpen":
			var params struct {
				TextDocument struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			currentURI = params.TextDocument.URI
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri": currentURI,
					"diagnostics": []map[string]any{{
						"range":    map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 3}},
						"severity": 1, "code": "E1", "source": "fake", "message": "fake diagnostic",
					}},
				},
			})
		case "textDocument/documentSymbol":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": []map[string]any{{
					"name": "Run", "kind": 12, "detail": "func",
					"range":          map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 2, "character": 1}},
					"selectionRange": map[string]any{"start": map[string]any{"line": 0, "character": 5}, "end": map[string]any{"line": 0, "character": 8}},
					"children": []map[string]any{{
						"name": "Nested", "kind": 13,
						"range":          map[string]any{"start": map[string]any{"line": 1, "character": 2}, "end": map[string]any{"line": 1, "character": 8}},
						"selectionRange": map[string]any{"start": map[string]any{"line": 1, "character": 2}, "end": map[string]any{"line": 1, "character": 8}},
					}},
				}},
			})
		case "workspace/symbol":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": []map[string]any{{
					"name": "Run", "kind": 12,
					"location": map[string]any{
						"uri":   currentURI,
						"range": map[string]any{"start": map[string]any{"line": 0, "character": 5}, "end": map[string]any{"line": 0, "character": 8}},
					},
				}},
			})
		case "textDocument/references":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": []map[string]any{{"uri": currentURI, "range": map[string]any{"start": map[string]any{"line": 0, "character": 5}, "end": map[string]any{"line": 0, "character": 8}}}},
			})
		case "textDocument/definition":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": map[string]any{"uri": currentURI, "range": map[string]any{"start": map[string]any{"line": 0, "character": 5}, "end": map[string]any{"line": 0, "character": 8}}},
			})
		case "textDocument/hover":
			writeFakeMessage(os.Stdout, map[string]any{
				"jsonrpc": "2.0", "id": json.RawMessage(msg.ID),
				"result": map[string]any{"contents": map[string]any{"kind": "markdown", "value": "func Run()"}},
			})
		case "shutdown":
			writeFakeMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg.ID), "result": nil})
		case "exit":
			os.Exit(0)
		default:
			if len(msg.ID) > 0 {
				writeFakeMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg.ID), "result": nil})
			}
		}
	}
}

func newFakeClient(t *testing.T) (*Client, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package main\n\nfunc Run() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CORVO_FAKE_LSP", "1")
	spec := *languageByID("go")
	spec.Args = []string{"-test.run=TestFakeLSPHelper"}
	client, err := startClient(context.Background(), &spec, os.Args[0], root)
	if err != nil {
		t.Fatalf("startClient: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = client.Close(ctx)
	})
	return client, file
}

func TestLSPClientOperations(t *testing.T) {
	client, file := newFakeClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	symbols, err := client.documentSymbols(ctx, file)
	if err != nil {
		t.Fatalf("documentSymbols: %v", err)
	}
	if len(symbols) != 1 || symbols[0].Name != "Run" || symbols[0].Kind != "Function" || symbols[0].Range.Start.Line != 1 || symbols[0].Range.Start.Column != 6 {
		t.Fatalf("unexpected symbols: %+v", symbols)
	}
	if len(symbols[0].Children) != 1 || symbols[0].Children[0].Name != "Nested" {
		t.Fatalf("unexpected child symbols: %+v", symbols[0].Children)
	}

	ws, err := client.workspaceSymbols(ctx, "Run")
	if err != nil || len(ws) != 1 || ws[0].Location == nil || ws[0].Location.URI == "" {
		t.Fatalf("workspaceSymbols = %+v, %v", ws, err)
	}

	pos := lspPosition{Line: 0, Character: 5}
	refs, err := client.locations(ctx, "textDocument/references", file, pos, map[string]any{"context": map[string]any{"includeDeclaration": true}})
	if err != nil || len(refs) != 1 || refs[0].File != "main.go" || refs[0].Range.Start.Line != 1 {
		t.Fatalf("references = %+v, %v", refs, err)
	}
	defs, err := client.locations(ctx, "textDocument/definition", file, pos, nil)
	if err != nil || len(defs) != 1 || defs[0].File != "main.go" {
		t.Fatalf("definition = %+v, %v", defs, err)
	}
	hover, err := client.hover(ctx, file, pos)
	if err != nil || hover == nil || hover.Contents != "func Run()" {
		t.Fatalf("hover = %+v, %v", hover, err)
	}
	diags, err := client.diagnostics(ctx, file)
	if err != nil || len(diags) != 1 || diags[0].Message != "fake diagnostic" || diags[0].Severity != "error" {
		t.Fatalf("diagnostics = %+v, %v", diags, err)
	}
}

func TestDetectResolveAndStatus(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/detect\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "package.json"), []byte(`{"name":"web"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	detections, err := Detect(root)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(detections) != 2 {
		t.Fatalf("detections = %+v, want go and typescript", detections)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "index.ts"), []byte("export const x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target, err := ResolveTarget(filepath.Join(root, "web", "index.ts"), "")
	if err != nil || target.Language.ID != "typescript" || target.Root != filepath.Join(root, "web") {
		t.Fatalf("ResolveTarget file = %+v, %v", target, err)
	}

	// Status reports an installed server via env override without installing.
	fakeBin := filepath.Join(t.TempDir(), "fake-gopls")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"CORVO_LSP_GO_BIN": fakeBin, "CORVO_LSP_AUTO_INSTALL": "1"}
	m := NewManager(t.TempDir(), func(key string) string { return env[key] })
	status, err := m.Status(root)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	for _, det := range status {
		if det.Language == "go" && (!det.Ready || det.Server != fakeBin) {
			t.Fatalf("go status = %+v, want ready with fake bin", det)
		}
	}
}

func TestResolveDirRootSelectsSingleLanguageSubworkspace(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/root\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(root, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, "tsconfig.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "worktrees", "ignored"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "worktrees", "ignored", "tsconfig.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".ds-sync"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ds-sync", "tsconfig.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	target, err := ResolveTarget(root, "typescript")
	if err != nil {
		t.Fatalf("ResolveTarget dir+typescript: %v", err)
	}
	if target.Root != web || target.Language.ID != "typescript" {
		t.Fatalf("target = %+v, want typescript web root", target)
	}
	detections, err := Detect(root)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	for _, det := range detections {
		if strings.Contains(det.Root, "worktrees") || strings.Contains(det.Root, ".ds-sync") {
			t.Fatalf("Detect included skipped directory: %+v", det)
		}
	}
}

func TestResolveDirRootReportsMultipleLanguageWorkspaces(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"one", "two"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "tsconfig.json"), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := ResolveTarget(root, "typescript")
	ce, ok := err.(*Error)
	if !ok || ce.Code != "multiple_workspaces" || !strings.Contains(ce.Message, "one") || !strings.Contains(ce.Message, "two") {
		t.Fatalf("ResolveTarget error = %#v, want multiple_workspaces with choices", err)
	}
}

func TestWorkspaceSymbolsRejectsServerWithoutCapability(t *testing.T) {
	spec := *languageByID("elixir")
	c := &Client{spec: &spec, serverCaps: map[string]json.RawMessage{"documentSymbolProvider": json.RawMessage("true")}}
	_, err := c.workspaceSymbols(context.Background(), "Query")
	ce, ok := err.(*Error)
	if !ok || ce.Code != "workspace_symbols_unsupported" {
		t.Fatalf("workspaceSymbols error = %#v, want workspace_symbols_unsupported", err)
	}
}

func TestEnsureServerFailsFastWhenMissingAndAutoDisabled(t *testing.T) {
	env := map[string]string{"CORVO_LSP_AUTO_INSTALL": "0"}
	m := NewManager(t.TempDir(), func(key string) string { return env[key] })
	spec := *languageByID("python")
	_, err := ensureServer(context.Background(), &spec, m.cacheDir, func(key string) string { return env[key] })
	if err == nil || !strings.Contains(err.Error(), "auto-install is disabled") {
		t.Fatalf("ensureServer error = %v, want auto-install disabled", err)
	}
}

func TestEnsureWithinRootRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape.go")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if err := ensureWithinRoot(root, link); err == nil || !strings.Contains(err.Error(), "outside workspace") {
		t.Fatalf("ensureWithinRoot symlink escape = %v, want outside workspace error", err)
	}
	inside := filepath.Join(root, "ok.go")
	if err := os.WriteFile(inside, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureWithinRoot(root, inside); err != nil {
		t.Fatalf("ensureWithinRoot inside file = %v, want nil", err)
	}
}

func TestIsAllowedGitHubDownloadURL(t *testing.T) {
	for _, okURL := range []string{
		"https://github.com/elixir-lsp/elixir-ls/releases/download/v0.27.0/elixir-ls.zip",
		"https://objects.githubusercontent.com/github-production-release-asset/foo.zip",
	} {
		if err := isAllowedGitHubDownloadURL(okURL); err != nil {
			t.Fatalf("expected allowed URL %q, got %v", okURL, err)
		}
	}
	for _, badURL := range []string{
		"http://github.com/elixir-lsp/elixir-ls/releases/download/v0.27.0/elixir-ls.zip",
		"https://evil.example.com/elixir-ls.zip",
		"https://github.com.evil.example/elixir-ls.zip",
	} {
		if err := isAllowedGitHubDownloadURL(badURL); err == nil {
			t.Fatalf("expected rejected URL %q, got nil", badURL)
		}
	}
}

func TestExtractZipRejectsSymlink(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "sym.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("/etc/passwd")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractZip(zipPath, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("extractZip symlink = %v, want symlink rejection", err)
	}
}
