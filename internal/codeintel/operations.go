package codeintel

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type SymbolsResult struct {
	Root     string   `json:"root"`
	Language string   `json:"language"`
	File     string   `json:"file,omitempty"`
	Symbols  []Symbol `json:"symbols"`
}

type LocationsResult struct {
	Root      string     `json:"root"`
	Language  string     `json:"language"`
	Locations []Location `json:"locations"`
}

type HoverResult struct {
	Root     string `json:"root"`
	Language string `json:"language"`
	File     string `json:"file"`
	Range    *Range `json:"range,omitempty"`
	Contents string `json:"contents"`
}

type DiagnosticsResult struct {
	Root        string       `json:"root"`
	Language    string       `json:"language"`
	File        string       `json:"file"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

func (c *Client) documentSymbols(ctx context.Context, file string) ([]Symbol, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, errorf("invalid_path", "resolve file: %v", err)
	}
	uri, _, _, err := c.ensureDocument(ctx, abs)
	if err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
	if err != nil {
		return nil, errorf("lsp_request_failed", "documentSymbol %s: %v", displayPath(c.root, abs), err)
	}
	var rows []rawSymbol
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, errorf("lsp_response_invalid", "decode documentSymbol response: %v", err)
		}
	}
	return convertSymbols(c.root, abs, rows), nil
}

func capabilityEnabled(raw json.RawMessage, ok bool) bool {
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null" && trimmed != "false"
}

func (c *Client) hasCapability(name string) bool {
	raw, ok := c.serverCaps[name]
	return capabilityEnabled(raw, ok)
}

func findTypeScriptPrimeFile(root string) string {
	var found string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if found != "" {
			return fs.SkipAll
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			if shouldSkipDetectDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(entry.Name())
		if strings.HasSuffix(lower, ".d.ts") {
			return nil
		}
		switch filepath.Ext(lower) {
		case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func (c *Client) primeTypeScriptWorkspace(ctx context.Context) error {
	if c.spec == nil || c.spec.ID != "typescript" {
		return nil
	}
	c.docMu.Lock()
	hasDocuments := len(c.documents) > 0
	c.docMu.Unlock()
	if hasDocuments {
		return nil
	}
	prime := findTypeScriptPrimeFile(c.root)
	if prime == "" {
		return nil
	}
	_, _, _, err := c.ensureDocument(ctx, prime)
	return err
}

func (c *Client) workspaceSymbols(ctx context.Context, query string) ([]rawSymbol, error) {
	if !c.hasCapability("workspaceSymbolProvider") {
		name := "language server"
		if c.spec != nil && strings.TrimSpace(c.spec.Name) != "" {
			name = c.spec.Name
		}
		return nil, errorf("workspace_symbols_unsupported", "%s does not advertise workspace/symbol support", name)
	}
	if err := c.primeTypeScriptWorkspace(ctx); err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, "workspace/symbol", map[string]any{"query": query})
	if err != nil && c.spec != nil && c.spec.ID == "typescript" && strings.Contains(err.Error(), "No Project") {
		// Some TypeScript servers still need an opened source document before
		// workspace/symbol sees the project; retry once after priming.
		if primeErr := c.primeTypeScriptWorkspace(ctx); primeErr == nil {
			raw, err = c.call(ctx, "workspace/symbol", map[string]any{"query": query})
		}
	}
	if err != nil {
		return nil, errorf("lsp_request_failed", "workspace/symbol: %v", err)
	}
	var rows []rawSymbol
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, errorf("lsp_response_invalid", "decode workspace/symbol response: %v", err)
		}
	}
	return rows, nil
}

func convertSymbols(root, defaultFile string, rows []rawSymbol) []Symbol {
	out := make([]Symbol, 0, len(rows))
	for _, row := range rows {
		file := defaultFile
		var r *lspRange
		if row.Range != nil {
			r = row.Range
			if row.SelectionRange != nil {
				r = row.SelectionRange
			}
		} else if row.Location != nil {
			file = uriToPath(row.Location.URI)
			r = &row.Location.Range
		}
		if r == nil {
			continue
		}
		symbol := Symbol{
			Name:      row.Name,
			Kind:      symbolKindName(row.Kind),
			Detail:    row.Detail,
			File:      displayPath(root, file),
			Range:     convertRange(*r),
			Container: row.ContainerName,
		}
		if len(row.Children) > 0 {
			symbol.Children = convertSymbols(root, file, row.Children)
		}
		out = append(out, symbol)
	}
	return out
}

func (c *Client) locations(ctx context.Context, method, file string, pos lspPosition, extra map[string]any) ([]Location, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, errorf("invalid_path", "resolve file: %v", err)
	}
	uri, _, _, err := c.ensureDocument(ctx, abs)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	}
	for k, v := range extra {
		params[k] = v
	}
	raw, err := c.call(ctx, method, params)
	if err != nil {
		return nil, errorf("lsp_request_failed", "%s: %v", method, err)
	}
	return decodeLocations(c.root, raw), nil
}

func decodeLocations(root string, raw json.RawMessage) []Location {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []Location{}
	}
	var items []json.RawMessage
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &items); err != nil {
			return []Location{}
		}
	} else {
		items = []json.RawMessage{raw}
	}
	out := make([]Location, 0, len(items))
	for _, item := range items {
		var loc rawLocation
		if err := json.Unmarshal(item, &loc); err != nil {
			continue
		}
		uri := loc.URI
		if uri == "" {
			uri = loc.TargetURI
		}
		var r lspRange
		switch {
		case loc.TargetSelectionRange != nil:
			r = *loc.TargetSelectionRange
		case loc.TargetRange != nil:
			r = *loc.TargetRange
		default:
			r = loc.Range
		}
		if uri == "" {
			continue
		}
		file := uriToPath(uri)
		out = append(out, Location{File: displayPath(root, file), Range: convertRange(r)})
	}
	return out
}

type rawLocation struct {
	URI                  string    `json:"uri"`
	Range                lspRange  `json:"range"`
	TargetURI            string    `json:"targetUri"`
	TargetRange          *lspRange `json:"targetRange"`
	TargetSelectionRange *lspRange `json:"targetSelectionRange"`
}

func (c *Client) hover(ctx context.Context, file string, pos lspPosition) (*Hover, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, errorf("invalid_path", "resolve file: %v", err)
	}
	uri, _, _, err := c.ensureDocument(ctx, abs)
	if err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	})
	if err != nil {
		return nil, errorf("lsp_request_failed", "hover: %v", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return &Hover{File: displayPath(c.root, abs), Contents: ""}, nil
	}
	var resp struct {
		Contents json.RawMessage `json:"contents"`
		Range    *lspRange       `json:"range"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, errorf("lsp_response_invalid", "decode hover response: %v", err)
	}
	out := &Hover{File: displayPath(c.root, abs), Contents: flattenMarkup(resp.Contents)}
	if resp.Range != nil {
		r := convertRange(*resp.Range)
		out.Range = &r
	}
	return out, nil
}

func flattenMarkup(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return flattenMarkupValue(value)
}

func flattenMarkupValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case map[string]any:
		if text, ok := v["value"].(string); ok {
			return text
		}
		if text, ok := v["text"].(string); ok {
			return text
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if text := flattenMarkupValue(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n\n")
	case nil:
		return ""
	default:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
}

func (c *Client) diagnostics(ctx context.Context, file string) ([]Diagnostic, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, errorf("invalid_path", "resolve file: %v", err)
	}
	uri := pathToURI(abs)
	c.diagMu.Lock()
	beforeVersion := c.diagVersion[uri]
	c.diagMu.Unlock()
	_, _, changed, err := c.ensureDocument(ctx, abs)
	if err != nil {
		return nil, err
	}
	if !changed && beforeVersion > 0 {
		c.diagMu.Lock()
		cached := append([]Diagnostic(nil), c.diagCache[uri]...)
		c.diagMu.Unlock()
		if cached == nil {
			cached = []Diagnostic{}
		}
		return cached, nil
	}
	if rawCap, ok := c.serverCaps["diagnosticProvider"]; ok {
		trimmedCap := strings.TrimSpace(string(rawCap))
		if trimmedCap != "" && trimmedCap != "null" && trimmedCap != "false" {
			raw, err := c.call(ctx, "textDocument/diagnostic", map[string]any{
				"textDocument": map[string]any{"uri": uri},
			})
			if err == nil {
				var report struct {
					Kind  string          `json:"kind"`
					Items []rawDiagnostic `json:"items"`
				}
				if unmarshalErr := json.Unmarshal(raw, &report); unmarshalErr == nil {
					diags := make([]Diagnostic, 0, len(report.Items))
					for _, item := range report.Items {
						diags = append(diags, Diagnostic{
							File: displayPath(c.root, abs), Range: convertRange(item.Range),
							Severity: severityName(item.Severity), Code: rawCode(item.Code),
							Source: item.Source, Message: item.Message,
						})
					}
					c.diagMu.Lock()
					c.diagCache[uri] = diags
					c.diagAt[uri] = time.Now()
					c.diagVersion[uri]++
					c.diagMu.Unlock()
					return diags, nil
				}
			}
		}
	}
	deadline := time.Now().Add(diagnosticsTimeout)
	for {
		c.diagMu.Lock()
		version := c.diagVersion[uri]
		cached := append([]Diagnostic(nil), c.diagCache[uri]...)
		c.diagMu.Unlock()
		if version > beforeVersion {
			if cached == nil {
				cached = []Diagnostic{}
			}
			return cached, nil
		}
		if time.Now().After(deadline) {
			return nil, errorf("diagnostics_timeout", "timed out waiting for diagnostics for %s", displayPath(c.root, abs))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.done:
			return nil, errorf("lsp_connection_closed", "language server exited while waiting for diagnostics")
		case <-time.After(80 * time.Millisecond):
		}
	}
}

func (c *Client) resolveSymbolPosition(ctx context.Context, file, symbolName string) (lspPosition, error) {
	symbols, err := c.documentSymbols(ctx, file)
	if err != nil {
		return lspPosition{}, err
	}
	wanted := strings.ToLower(strings.TrimSpace(symbolName))
	var exact, partial *Symbol
	var find func([]Symbol)
	find = func(items []Symbol) {
		for i := range items {
			item := &items[i]
			lower := strings.ToLower(item.Name)
			if lower == wanted && exact == nil {
				exact = item
			} else if strings.Contains(lower, wanted) && partial == nil {
				partial = item
			}
			find(item.Children)
		}
	}
	find(symbols)
	found := exact
	if found == nil {
		found = partial
	}
	if found == nil {
		return lspPosition{}, errorf("symbol_not_found", "symbol %q not found in %s", symbolName, displayPath(c.root, file))
	}
	return lspPosition{Line: found.Range.Start.Line - 1, Character: found.Range.Start.Column - 1}, nil
}

func (m *Manager) targetClient(ctx context.Context, path, language string) (Target, *Client, error) {
	target, err := ResolveTarget(path, language)
	if err != nil {
		return Target{}, nil, err
	}
	client, err := m.ensureClient(ctx, target.Language, target.Root)
	if err != nil {
		return Target{}, nil, err
	}
	return target, client, nil
}

// Status returns detected language workspaces and server readiness.
func (m *Manager) StatusReport(root string) ([]Detection, error) { return m.Status(root) }

// DocumentSymbols returns the symbol tree for a file.
func (m *Manager) DocumentSymbols(ctx context.Context, path, language string) (SymbolsResult, error) {
	target, client, err := m.targetClient(ctx, path, language)
	if err != nil {
		return SymbolsResult{}, err
	}
	if target.File == "" {
		return SymbolsResult{}, errorf("invalid_argument", "path must be a file for document symbols; use workspace symbols for a directory")
	}
	symbols, err := client.documentSymbols(ctx, target.File)
	if err != nil {
		return SymbolsResult{}, err
	}
	if symbols == nil {
		symbols = []Symbol{}
	}
	return SymbolsResult{Root: target.Root, Language: target.Language.ID, File: displayPath(target.Root, target.File), Symbols: symbols}, nil
}

// WorkspaceSymbols searches symbols across a workspace.
func (m *Manager) WorkspaceSymbols(ctx context.Context, query, path, language string, limit int) (SymbolsResult, error) {
	target, client, err := m.targetClient(ctx, path, language)
	if err != nil {
		return SymbolsResult{}, err
	}
	rows, err := client.workspaceSymbols(ctx, query)
	if err != nil {
		return SymbolsResult{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	symbols := convertSymbols(target.Root, "", rows)
	if len(symbols) > limit {
		symbols = symbols[:limit]
	}
	if symbols == nil {
		symbols = []Symbol{}
	}
	return SymbolsResult{Root: target.Root, Language: target.Language.ID, Symbols: symbols}, nil
}

// DocumentSymbolsPath is a convenience wrapper using Default.
func DocumentSymbolsPath(ctx context.Context, path, language string) (SymbolsResult, error) {
	return Default().DocumentSymbols(ctx, path, language)
}

func (m *Manager) References(ctx context.Context, path, symbol string, pos *Position, includeDeclaration bool) (LocationsResult, error) {
	target, client, err := m.targetClient(ctx, path, "")
	if err != nil {
		return LocationsResult{}, err
	}
	if target.File == "" {
		return LocationsResult{}, errorf("invalid_argument", "path must be a file")
	}
	var lspPos lspPosition
	if pos != nil {
		lspPos, err = lspPositionFromUser(*pos)
		if err != nil {
			return LocationsResult{}, err
		}
	} else if strings.TrimSpace(symbol) != "" {
		lspPos, err = client.resolveSymbolPosition(ctx, target.File, symbol)
		if err != nil {
			return LocationsResult{}, err
		}
	} else {
		return LocationsResult{}, errorf("invalid_argument", "provide line/character or symbol name")
	}
	locs, err := client.locations(ctx, "textDocument/references", target.File, lspPos, map[string]any{
		"context": map[string]any{"includeDeclaration": includeDeclaration},
	})
	if err != nil {
		return LocationsResult{}, err
	}
	if locs == nil {
		locs = []Location{}
	}
	return LocationsResult{Root: target.Root, Language: target.Language.ID, Locations: locs}, nil
}

func (m *Manager) Definition(ctx context.Context, path, symbol string, pos *Position) (LocationsResult, error) {
	target, client, err := m.targetClient(ctx, path, "")
	if err != nil {
		return LocationsResult{}, err
	}
	if target.File == "" {
		return LocationsResult{}, errorf("invalid_argument", "path must be a file")
	}
	var lspPos lspPosition
	if pos != nil {
		lspPos, err = lspPositionFromUser(*pos)
		if err != nil {
			return LocationsResult{}, err
		}
	} else if strings.TrimSpace(symbol) != "" {
		lspPos, err = client.resolveSymbolPosition(ctx, target.File, symbol)
		if err != nil {
			return LocationsResult{}, err
		}
	} else {
		return LocationsResult{}, errorf("invalid_argument", "provide line/character or symbol name")
	}
	locs, err := client.locations(ctx, "textDocument/definition", target.File, lspPos, nil)
	if err != nil {
		return LocationsResult{}, err
	}
	if locs == nil {
		locs = []Location{}
	}
	return LocationsResult{Root: target.Root, Language: target.Language.ID, Locations: locs}, nil
}

func (m *Manager) Hover(ctx context.Context, path, symbol string, pos *Position) (HoverResult, error) {
	target, client, err := m.targetClient(ctx, path, "")
	if err != nil {
		return HoverResult{}, err
	}
	if target.File == "" {
		return HoverResult{}, errorf("invalid_argument", "path must be a file")
	}
	var lspPos lspPosition
	if pos != nil {
		lspPos, err = lspPositionFromUser(*pos)
		if err != nil {
			return HoverResult{}, err
		}
	} else if strings.TrimSpace(symbol) != "" {
		lspPos, err = client.resolveSymbolPosition(ctx, target.File, symbol)
		if err != nil {
			return HoverResult{}, err
		}
	} else {
		return HoverResult{}, errorf("invalid_argument", "provide line/character or symbol name")
	}
	hover, err := client.hover(ctx, target.File, lspPos)
	if err != nil {
		return HoverResult{}, err
	}
	if hover == nil {
		hover = &Hover{File: displayPath(target.Root, target.File)}
	}
	return HoverResult{Root: target.Root, Language: target.Language.ID, File: hover.File, Range: hover.Range, Contents: hover.Contents}, nil
}

func (m *Manager) Diagnostics(ctx context.Context, path string) (DiagnosticsResult, error) {
	target, client, err := m.targetClient(ctx, path, "")
	if err != nil {
		return DiagnosticsResult{}, err
	}
	if target.File == "" {
		return DiagnosticsResult{}, errorf("invalid_argument", "path must be a file")
	}
	diags, err := client.diagnostics(ctx, target.File)
	if err != nil {
		return DiagnosticsResult{}, err
	}
	if diags == nil {
		diags = []Diagnostic{}
	}
	return DiagnosticsResult{Root: target.Root, Language: target.Language.ID, File: displayPath(target.Root, target.File), Diagnostics: diags}, nil
}

// Ensure os import used for future file checks.
var _ = os.ErrNotExist
