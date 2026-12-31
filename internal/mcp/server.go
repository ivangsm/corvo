// Package mcp implements Corvo's MCP JSON-RPC 2.0 server over stdio.
//
// The transport is newline-delimited JSON-RPC: one JSON object per input line
// and exactly one compact JSON object per output line for requests. Logging or
// diagnostics never go to the protocol output stream. Tool parameters are
// validated locally against the advertised JSON schemas; Corvo API and domain
// failures are returned as MCP tool results with isError=true and a structured
// JSON error payload.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/ivangsm/corvo/internal/client"
)

const (
	// DefaultVersion is the MCP server version reported when Config.Version is
	// blank.
	DefaultVersion = "0.4.2"
	// DefaultInstructions is returned in the MCP initialize response so clients
	// such as OpenCode inject the Corvo context-first and learning protocol.
	DefaultInstructions = "Corvo is the project memory, task, code intelligence, and learning plane. Before acting, call corvo_context with a focused query (pass the active project_id when known, or omit it when the schema marks project_id optional and the server supplies a default; never pass a repository name as project_id); obey effective instructions and active lessons and cite memory keys from citations. During work, use corvo_search/corvo_memory_get when a snippet is insufficient, corvo_code_* tools (status, symbols, find_symbol, references, definition, hover, diagnostics) for LSP-backed code navigation — always passing an explicit path inside the target repository when cwd may differ and a subproject path/language for multi-workspace repositories — corvo_task_* and corvo_workflow_* tools for task state, and record durable findings with corvo_capture (source automatic/task), corrections with corvo_feedback, false assumptions with corvo_mistake, and reusable rules with corvo_lesson_propose (evidence required). Never write canonical memory on your own initiative; lesson candidates require human review. Report confirmed effects only and never claim success without verification."

	// fallbackProtocolVersion is used when initialize omits protocolVersion.
	fallbackProtocolVersion = "2025-06-18"

	// maxMessageBytes caps a single input line. Larger lines are drained and
	// answered with a parse error without terminating the server.
	maxMessageBytes = 4 << 20
)

// JSON-RPC 2.0 error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Config configures a Server. Client is required. Version defaults to
// DefaultVersion and Stderr defaults to io.Discard.
type Config struct {
	Client           *client.Client
	Version          string
	Instructions     string
	Stderr           io.Writer
	DefaultProjectID string
}

// Server is an MCP JSON-RPC 2.0 server for a single Corvo API client.
type Server struct {
	client           *client.Client
	version          string
	instructions     string
	stderr           io.Writer
	defaultProjectID string
	tools            []toolSpec
	toolByName       map[string]*toolSpec
	inflightMu       sync.Mutex
	inflight         map[string]context.CancelFunc
}

// New validates cfg and returns a Server.
func New(cfg Config) (*Server, error) {
	if cfg.Client == nil {
		return nil, fmt.Errorf("mcp: client is required")
	}
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultVersion
	}
	stderr := cfg.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	defaultProjectID := strings.TrimSpace(cfg.DefaultProjectID)
	tools := buildTools()
	if defaultProjectID != "" {
		tools = applyDefaultProject(tools, defaultProjectID)
	}
	byName := make(map[string]*toolSpec, len(tools))
	for i := range tools {
		byName[tools[i].Name] = &tools[i]
	}
	instructions := strings.TrimSpace(cfg.Instructions)
	if defaultProjectID != "" {
		note := fmt.Sprintf("Active Corvo project_id: %s. Project-scoped tools default to this project when project_id is omitted; never pass a repository name as project_id.", defaultProjectID)
		if instructions == "" {
			instructions = note
		} else {
			instructions = instructions + " " + note
		}
	}
	return &Server{
		client:           cfg.Client,
		version:          version,
		instructions:     instructions,
		stderr:           stderr,
		defaultProjectID: defaultProjectID,
		tools:            tools,
		toolByName:       byName,
		inflight:         map[string]context.CancelFunc{},
	}, nil
}

func applyDefaultProject(tools []toolSpec, defaultProjectID string) []toolSpec {
	for i := range tools {
		if !tools[i].requiresProject {
			continue
		}
		required, ok := tools[i].InputSchema["required"].([]string)
		if !ok {
			continue
		}
		filtered := make([]string, 0, len(required))
		for _, field := range required {
			if field != "project_id" {
				filtered = append(filtered, field)
			}
		}
		tools[i].InputSchema["required"] = filtered
		props, ok := tools[i].InputSchema["properties"].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := props["project_id"]; ok {
			props["project_id"] = map[string]any{
				"type":        "string",
				"description": fmt.Sprintf("Optional project ID; defaults to %s.", defaultProjectID),
			}
		}
	}
	return tools
}

type readResult struct {
	line    []byte
	tooLong bool
	err     error
}

// Serve reads newline-delimited JSON-RPC messages from in and writes responses
// to out until in reaches EOF or ctx is canceled. Input read errors and output
// write errors are returned. A message exceeding 4 MiB is discarded and
// answered with a -32700 parse error while the server keeps running.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if s == nil {
		return fmt.Errorf("mcp: server is nil")
	}
	if ctx == nil {
		return fmt.Errorf("mcp: context is required")
	}
	if in == nil {
		return fmt.Errorf("mcp: input reader is required")
	}
	if out == nil {
		return fmt.Errorf("mcp: output writer is required")
	}

	results := make(chan readResult, 1)
	go func() {
		reader := bufio.NewReaderSize(in, 64*1024)
		for {
			line, tooLong, err := readBoundedLine(reader, maxMessageBytes)
			select {
			case results <- readResult{line: line, tooLong: tooLong, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var (
		writeMu    sync.Mutex
		wg         sync.WaitGroup
		writeErr   error
		writeErrMu sync.Mutex
	)
	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		writeErrMu.Lock()
		if writeErr == nil {
			writeErr = err
		}
		writeErrMu.Unlock()
	}
	getWriteErr := func() error {
		writeErrMu.Lock()
		defer writeErrMu.Unlock()
		return writeErr
	}
	send := func(v any) error {
		writeMu.Lock()
		err := writeJSONLine(out, v)
		writeMu.Unlock()
		if err != nil {
			recordWriteErr(err)
		}
		return err
	}

	for {
		if err := getWriteErr(); err != nil {
			wg.Wait()
			return err
		}
		var res readResult
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		case res = <-results:
		}

		if res.tooLong {
			if err := send(errorResponse(json.RawMessage("null"), codeParseError, "Parse error: message exceeds maximum size", nil)); err != nil {
				wg.Wait()
				return err
			}
			if res.err != nil {
				wg.Wait()
				if errors.Is(res.err, io.EOF) {
					return getWriteErr()
				}
				return res.err
			}
			continue
		}

		trimmed := bytes.TrimSpace(res.line)
		if len(trimmed) > 0 {
			if s.isConcurrentToolCall(trimmed) {
				reqLine := append([]byte(nil), trimmed...)
				wg.Add(1)
				go func() {
					defer wg.Done()
					resp := s.processMessage(ctx, reqLine)
					if resp != nil {
						_ = send(resp)
					}
				}()
			} else {
				resp := s.processMessage(ctx, trimmed)
				if resp != nil {
					if err := send(resp); err != nil {
						wg.Wait()
						return err
					}
				}
			}
		}

		if res.err != nil {
			wg.Wait()
			if err := getWriteErr(); err != nil {
				return err
			}
			if errors.Is(res.err, io.EOF) {
				return nil
			}
			return res.err
		}
	}
}

func (s *Server) isConcurrentToolCall(line []byte) bool {
	var envelope struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return false
	}
	if envelope.Method != "tools/call" || len(bytes.TrimSpace(envelope.ID)) == 0 {
		return false
	}
	// Run LSP codeintel calls concurrently so slow server startup/auto-install
	// never blocks ping or fast HTTP memory/task calls, while HTTP calls retain
	// deterministic arrival ordering.
	return strings.HasPrefix(envelope.Params.Name, "corvo_code_")
}

func (s *Server) handleCancelled(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(params, &p); err != nil || len(bytes.TrimSpace(p.RequestID)) == 0 {
		return
	}
	key := string(bytes.TrimSpace(p.RequestID))
	s.inflightMu.Lock()
	cancel := s.inflight[key]
	s.inflightMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// readBoundedLine reads one newline-delimited line while retaining at most max
// bytes. An oversized line is drained through its newline and reported with
// tooLong; a final line without a trailing newline is returned with io.EOF.
func readBoundedLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		frag, e := r.ReadSlice('\n')
		if len(frag) > 0 {
			if tooLong || len(buf)+len(frag) > max {
				tooLong = true
				if e == nil {
					return nil, true, nil
				}
				if e == bufio.ErrBufferFull {
					continue
				}
				if errors.Is(e, io.EOF) {
					return nil, true, io.EOF
				}
				return nil, true, e
			}
			buf = append(buf, frag...)
		}
		if e == nil {
			return buf, false, nil
		}
		if e == bufio.ErrBufferFull {
			continue
		}
		if errors.Is(e, io.EOF) {
			return buf, tooLong, io.EOF
		}
		return buf, tooLong, e
	}
}

func writeJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("mcp: encode response: %w", err)
	}
	data = append(data, '\n')
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return fmt.Errorf("mcp: write response: %w", err)
		}
		if n <= 0 {
			return fmt.Errorf("mcp: write response: %w", io.ErrShortWrite)
		}
		data = data[n:]
	}
	return nil
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

func errorResponse(id json.RawMessage, code int, message string, data any) map[string]any {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   rpcError{Code: code, Message: message, Data: data},
	}
}

func resultResponse(id json.RawMessage, result any) map[string]any {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
}

func validRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '"':
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	case 'n':
		return bytes.Equal(trimmed, []byte("null"))
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return false
		}
		_, ok := v.(json.Number)
		return ok
	default:
		return false
	}
}

func (s *Server) processMessage(ctx context.Context, line []byte) map[string]any {
	if !json.Valid(line) {
		return errorResponse(json.RawMessage("null"), codeParseError, "Parse error", nil)
	}
	if line[0] != '{' {
		return errorResponse(json.RawMessage("null"), codeInvalidRequest, "Invalid Request", nil)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return errorResponse(json.RawMessage("null"), codeParseError, "Parse error", nil)
	}

	rawID, hasID := fields["id"]
	var id json.RawMessage
	idValid := false
	if hasID {
		id = bytes.TrimSpace(rawID)
		idValid = validRPCID(id)
	}
	responseID := json.RawMessage("null")
	if hasID && idValid {
		responseID = id
	}

	rawVersion, ok := fields["jsonrpc"]
	if !ok {
		return errorResponse(responseID, codeInvalidRequest, "Invalid Request: jsonrpc must be \"2.0\"", nil)
	}
	var version string
	if err := json.Unmarshal(rawVersion, &version); err != nil || version != "2.0" {
		return errorResponse(responseID, codeInvalidRequest, "Invalid Request: jsonrpc must be \"2.0\"", nil)
	}
	if hasID && !idValid {
		return errorResponse(json.RawMessage("null"), codeInvalidRequest, "Invalid Request: id must be a string, number, or null", nil)
	}

	rawMethod, ok := fields["method"]
	if !ok {
		return errorResponse(responseID, codeInvalidRequest, "Invalid Request: method is required", nil)
	}
	var method string
	if err := json.Unmarshal(rawMethod, &method); err != nil || strings.TrimSpace(method) == "" {
		return errorResponse(responseID, codeInvalidRequest, "Invalid Request: method must be a nonblank string", nil)
	}

	// Valid envelopes without an id are notifications and never receive a
	// response, even when the method is unknown or is tools/call.
	if !hasID {
		if method == "notifications/cancelled" {
			s.handleCancelled(fields["params"])
		}
		return nil
	}
	if method == "notifications/initialized" {
		return nil
	}

	callCtx := ctx
	var cancelKey string
	if method == "tools/call" && len(bytes.TrimSpace(responseID)) > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithCancel(ctx)
		cancelKey = string(bytes.TrimSpace(responseID))
		s.inflightMu.Lock()
		s.inflight[cancelKey] = cancel
		s.inflightMu.Unlock()
		defer func() {
			s.inflightMu.Lock()
			delete(s.inflight, cancelKey)
			s.inflightMu.Unlock()
			cancel()
		}()
	}

	result, rpcErr := s.dispatch(callCtx, method, fields["params"])
	if rpcErr != nil {
		return errorResponse(responseID, rpcErr.Code, rpcErr.Message, rpcErr.Data)
	}
	return resultResponse(responseID, result)
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		result, err := s.initialize(params)
		if err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
		}
		return result, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolDescriptors()}, nil
	case "tools/call":
		return s.callTool(ctx, params)
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "Method not found"}
	}
}

// initialize negotiates the protocol version by echoing any nonblank version
// requested by the client and falling back to 2025-06-18 when none is supplied.
// The tool surface is intentionally stable across MCP revisions, so echoing the
// client's requested version maximizes compatibility without changing behavior.
func (s *Server) initialize(params json.RawMessage) (map[string]any, error) {
	requested := ""
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		value, err := decodeJSONValue(trimmed)
		if err != nil {
			return nil, fmt.Errorf("params must be an object")
		}
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("params must be an object")
		}
		if pv, exists := obj["protocolVersion"]; exists && pv != nil {
			str, ok := pv.(string)
			if !ok {
				return nil, fmt.Errorf("protocolVersion must be a string")
			}
			requested = strings.TrimSpace(str)
		}
	}
	protocolVersion := fallbackProtocolVersion
	if requested != "" {
		protocolVersion = requested
	}
	return map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    "corvo-mcp",
			"version": s.version,
		},
		"instructions": s.instructions,
	}, nil
}

func decodeJSONValue(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	return value, nil
}
