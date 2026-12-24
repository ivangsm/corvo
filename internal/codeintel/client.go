package codeintel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRPCBodyBytes    = 64 << 20
	maxDocumentBytes   = 8 << 20
	initializeTimeout  = 60 * time.Second
	requestTimeout     = 30 * time.Second
	diagnosticsTimeout = 4 * time.Second
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

type rawSymbol struct {
	Name           string       `json:"name"`
	Kind           int          `json:"kind"`
	Detail         string       `json:"detail,omitempty"`
	ContainerName  string       `json:"containerName,omitempty"`
	Range          *lspRange    `json:"range,omitempty"`
	SelectionRange *lspRange    `json:"selectionRange,omitempty"`
	Location       *lspLocation `json:"location,omitempty"`
	Children       []rawSymbol  `json:"children,omitempty"`
}

type rawDiagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity"`
	Code     any      `json:"code"`
	Source   string   `json:"source"`
	Message  string   `json:"message"`
}

type Client struct {
	spec        *languageSpec
	root        string
	serverPath  string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      io.ReadCloser
	stderr      *boundedBuffer
	writeMu     sync.Mutex
	nextID      atomic.Int64
	pendingMu   sync.Mutex
	pending     map[int64]chan rpcMessage
	docMu       sync.Mutex
	documents   map[string]docState
	diagMu      sync.Mutex
	diagCache   map[string][]Diagnostic
	diagAt      map[string]time.Time
	diagVersion map[string]int
	done        chan struct{}
	closeOnce   sync.Once
	closeErr    error
	serverCaps  map[string]json.RawMessage
}

type docState struct {
	version int
	hash    [32]byte
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len()+len(p) > b.max {
		keep := b.max / 2
		raw := b.buf.Bytes()
		if len(raw) > keep {
			raw = raw[len(raw)-keep:]
		}
		b.buf.Reset()
		b.buf.Write(raw)
	}
	if len(p) > b.max {
		p = p[len(p)-b.max:]
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startClient(ctx context.Context, spec *languageSpec, serverPath, root string) (*Client, error) {
	if spec == nil {
		return nil, errorf("unsupported_language", "language specification is required")
	}
	if strings.TrimSpace(serverPath) == "" {
		return nil, errorf("language_server_missing", "language server path is required for %s", spec.Name)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, errorf("invalid_path", "resolve workspace root: %v", err)
	}
	cmd := exec.Command(serverPath, spec.Args...)
	cmd.Dir = absRoot
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errorf("lsp_start_failed", "open language server stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, errorf("lsp_start_failed", "open language server stdout: %v", err)
	}
	stderr := &boundedBuffer{max: 8 << 10}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, errorf("lsp_start_failed", "start %s: %v", spec.Name, err)
	}
	c := &Client{
		spec:        spec,
		root:        absRoot,
		serverPath:  serverPath,
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		pending:     map[int64]chan rpcMessage{},
		documents:   map[string]docState{},
		diagCache:   map[string][]Diagnostic{},
		diagAt:      map[string]time.Time{},
		diagVersion: map[string]int{},
		done:        make(chan struct{}),
		serverCaps:  map[string]json.RawMessage{},
	}
	go c.readLoop()
	initCtx, cancel := context.WithTimeout(ctx, initializeTimeout)
	defer cancel()
	if err := c.initialize(initCtx); err != nil {
		_ = c.Close(context.Background())
		return nil, err
	}
	return c, nil
}

func (c *Client) initialize(ctx context.Context) error {
	params := map[string]any{
		"processId": os.Getpid(),
		"rootPath":  c.root,
		"rootUri":   pathToURI(c.root),
		"capabilities": map[string]any{
			"workspace": map[string]any{
				"workspaceFolders": true,
				"symbol":           map[string]any{"symbolKind": map[string]any{"valueSet": symbolKindValues()}},
				"configuration":    true,
			},
			"textDocument": map[string]any{
				"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
				"references":     map[string]any{},
				"definition":     map[string]any{"linkSupport": true},
				"hover":          map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"synchronization": map[string]any{
					"dynamicRegistration": false,
					"willSave":            false,
					"willSaveWaitUntil":   false,
					"didSave":             false,
				},
				"publishDiagnostics": map[string]any{
					"relatedInformation": true,
					"versionSupport":     false,
				},
				"diagnostic": map[string]any{"dynamicRegistration": false},
			},
			"window": map[string]any{"workDoneProgress": true},
		},
		"workspaceFolders": []map[string]any{{"uri": pathToURI(c.root), "name": filepath.Base(c.root)}},
	}
	if c.spec.ID == "typescript" {
		serverDir := filepath.Dir(c.serverPath)
		nodeModules := filepath.Dir(serverDir)
		prefix := filepath.Dir(nodeModules)
		tsdk := filepath.Join(prefix, "node_modules", "typescript", "lib")
		if info, statErr := os.Stat(filepath.Join(tsdk, "tsserver.js")); statErr == nil && !info.IsDir() {
			params["initializationOptions"] = map[string]any{
				"typescript": map[string]any{"tsdk": tsdk},
			}
		}
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return errorf("lsp_initialize_failed", "initialize %s: %v (stderr: %s)", c.spec.Name, err, strings.TrimSpace(c.stderr.String()))
	}
	var initResult struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &initResult)
		if initResult.Capabilities != nil {
			c.serverCaps = initResult.Capabilities
		}
	}
	if err := c.notify("initialized", map[string]any{}); err != nil {
		return errorf("lsp_initialize_failed", "send initialized: %v", err)
	}
	return nil
}

func (c *Client) readLoop() {
	defer close(c.done)
	reader := bufio.NewReaderSize(c.stdout, 64*1024)
	for {
		body, err := readRPCMessage(reader)
		if err != nil {
			c.failPending(errorf("lsp_connection_closed", "language server connection closed: %v (stderr: %s)", err, strings.TrimSpace(c.stderr.String())))
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 && string(msg.ID) != "null" {
				go c.handleServerRequest(msg)
			} else {
				c.handleNotification(msg)
			}
			continue
		}
		if len(msg.ID) == 0 {
			continue
		}
		id, ok := parseRPCID(msg.ID)
		if !ok {
			continue
		}
		c.pendingMu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

func (c *Client) handleServerRequest(msg rpcMessage) {
	var result any
	switch msg.Method {
	case "workspace/configuration":
		var params struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		values := make([]any, len(params.Items))
		result = values
	case "workspace/workspaceFolders":
		result = []map[string]any{{"uri": pathToURI(c.root), "name": filepath.Base(c.root)}}
	case "workspace/applyEdit":
		result = map[string]any{"applied": false, "failureReason": "Corvo code intelligence is read-only"}
	case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create":
		result = nil
	default:
		_ = c.writeMessage(rpcMessage{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + msg.Method},
		})
		return
	}
	payload, _ := json.Marshal(result)
	_ = c.writeMessage(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: payload})
}

func (c *Client) handleNotification(msg rpcMessage) {
	if msg.Method != "textDocument/publishDiagnostics" {
		return
	}
	var params struct {
		URI         string          `json:"uri"`
		Diagnostics []rawDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	file := uriToPath(params.URI)
	diags := make([]Diagnostic, 0, len(params.Diagnostics))
	for _, raw := range params.Diagnostics {
		diags = append(diags, Diagnostic{
			File:     displayPath(c.root, file),
			Range:    convertRange(raw.Range),
			Severity: severityName(raw.Severity),
			Code:     rawCode(raw.Code),
			Source:   raw.Source,
			Message:  raw.Message,
		})
	}
	c.diagMu.Lock()
	c.diagCache[params.URI] = diags
	c.diagAt[params.URI] = time.Now()
	c.diagVersion[params.URI]++
	c.diagMu.Unlock()
}

func (c *Client) failPending(err error) {
	c.pendingMu.Lock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		select {
		case ch <- rpcMessage{Error: &rpcError{Code: -32000, Message: err.Error()}}:
		default:
		}
	}
	c.pendingMu.Unlock()
}

func readRPCMessage(reader *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		value := strings.TrimSpace(line[colon+1:])
		if key == "content-length" {
			n, parseErr := strconv.Atoi(value)
			if parseErr != nil || n < 0 || n > maxRPCBodyBytes {
				return nil, fmt.Errorf("invalid Content-Length %q", value)
			}
			contentLength = n
		}
	}
	if contentLength < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (c *Client) writeMessage(msg rpcMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *Client) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.writeMessage(rpcMessage{JSONRPC: "2.0", Method: method, Params: raw})
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcMessage, 1)
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()
	removePending := func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}
	idRaw, _ := json.Marshal(id)
	if err := c.writeMessage(rpcMessage{JSONRPC: "2.0", ID: idRaw, Method: method, Params: raw}); err != nil {
		removePending()
		return nil, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, requestTimeout)
		defer cancel()
	}
	select {
	case <-ctx.Done():
		removePending()
		return nil, ctx.Err()
	case <-c.done:
		removePending()
		return nil, errors.New("language server exited")
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("LSP error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
}

func parseRPCID(raw json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0, false
	}
	if strings.HasPrefix(trimmed, "\"") {
		return 0, false
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// Close shuts down the language server and releases resources.
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		shutdownCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, _ = c.call(shutdownCtx, "shutdown", nil)
		_ = c.notify("exit", nil)
		_ = c.stdin.Close()
		done := make(chan struct{})
		go func() {
			_ = c.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			<-done
		}
		c.closeErr = nil
	})
	return c.closeErr
}

func (c *Client) ensureDocument(ctx context.Context, file string) (string, string, bool, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", "", false, errorf("invalid_path", "resolve file: %v", err)
	}
	if err := ensureWithinRoot(c.root, abs); err != nil {
		return "", "", false, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", false, errorf("not_found", "stat %s: %v", abs, err)
	}
	if info.IsDir() {
		return "", "", false, errorf("invalid_argument", "%s is a directory, expected a file", abs)
	}
	if info.Size() > maxDocumentBytes {
		return "", "", false, errorf("file_too_large", "%s exceeds %d bytes", abs, maxDocumentBytes)
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		return "", "", false, errorf("read_failed", "read %s: %v", abs, err)
	}
	uri := pathToURI(abs)
	languageID := lspLanguageID(c.spec, abs)
	hash := sha256.Sum256(content)
	c.docMu.Lock()
	defer c.docMu.Unlock()
	state, opened := c.documents[uri]
	if !opened {
		params := map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": languageID,
				"version":    1,
				"text":       string(content),
			},
		}
		if err := c.notify("textDocument/didOpen", params); err != nil {
			return "", "", false, errorf("lsp_notify_failed", "open %s: %v", displayPath(c.root, abs), err)
		}
		c.documents[uri] = docState{version: 1, hash: hash}
		return uri, string(content), true, nil
	}
	if state.hash != hash {
		state.version++
		params := map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": state.version},
			"contentChanges": []map[string]any{{"text": string(content)}},
		}
		if err := c.notify("textDocument/didChange", params); err != nil {
			return "", "", false, errorf("lsp_notify_failed", "refresh %s: %v", displayPath(c.root, abs), err)
		}
		state.hash = hash
		c.documents[uri] = state
		return uri, string(content), true, nil
	}
	return uri, string(content), false, nil
}

func pathToURI(absPath string) string {
	absPath = filepath.ToSlash(absPath)
	if !strings.HasPrefix(absPath, "/") {
		absPath = "/" + absPath
	}
	u := url.URL{Scheme: "file", Path: absPath}
	return u.String()
}

func uriToPath(rawURI string) string {
	if strings.HasPrefix(rawURI, "file://") {
		u, err := url.Parse(rawURI)
		if err == nil && u.Path != "" {
			path, err := url.PathUnescape(u.Path)
			if err != nil {
				path = u.Path
			}
			if path != "" {
				return filepath.FromSlash(path)
			}
		}
		trimmed := strings.TrimPrefix(rawURI, "file://")
		decoded, err := url.PathUnescape(trimmed)
		if err == nil {
			return decoded
		}
		return trimmed
	}
	return rawURI
}

func displayPath(root, file string) string {
	absRoot, err1 := filepath.Abs(root)
	absFile, err2 := filepath.Abs(file)
	if err1 == nil && err2 == nil {
		if rel, err := filepath.Rel(absRoot, absFile); err == nil && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(file)
}

func convertPosition(pos lspPosition) Position {
	return Position{Line: pos.Line + 1, Column: pos.Character + 1}
}

func convertRange(r lspRange) Range {
	return Range{Start: convertPosition(r.Start), End: convertPosition(r.End)}
}

func lspPositionFromUser(pos Position) (lspPosition, error) {
	if pos.Line < 1 || pos.Column < 1 {
		return lspPosition{}, errorf("invalid_argument", "line and character must be 1-based positive integers")
	}
	return lspPosition{Line: pos.Line - 1, Character: pos.Column - 1}, nil
}

func severityName(severity int) string {
	switch severity {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "information"
	case 4:
		return "hint"
	default:
		return "error"
	}
}

func rawCode(v any) string {
	switch code := v.(type) {
	case string:
		return code
	case float64:
		return strconv.FormatInt(int64(code), 10)
	case json.Number:
		return code.String()
	case nil:
		return ""
	default:
		raw, _ := json.Marshal(code)
		return string(raw)
	}
}

func symbolKindName(kind int) string {
	names := map[int]string{
		1: "File", 2: "Module", 3: "Namespace", 4: "Package", 5: "Class",
		6: "Method", 7: "Property", 8: "Field", 9: "Constructor", 10: "Enum",
		11: "Interface", 12: "Function", 13: "Variable", 14: "Constant",
		15: "String", 16: "Number", 17: "Boolean", 18: "Array", 19: "Object",
		20: "Key", 21: "Null", 22: "EnumMember", 23: "Struct", 24: "Event",
		25: "Operator", 26: "TypeParameter",
	}
	if name, ok := names[kind]; ok {
		return name
	}
	return "Symbol"
}

func symbolKindValues() []int {
	values := make([]int, 0, 26)
	for i := 1; i <= 26; i++ {
		values = append(values, i)
	}
	return values
}
