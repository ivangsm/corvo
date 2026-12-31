package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/id"
)

const testToken = "super-secret-test-token-xyz"

type recordedRequest struct {
	Method   string
	Path     string
	RawQuery string
	Query    url.Values
	Header   http.Header
	Body     []byte
}

type fakeAPI struct {
	server *httptest.Server
	mu     sync.Mutex
	reqs   []recordedRequest
}

func newFakeAPI(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*client.Client, *fakeAPI) {
	t.Helper()
	fake := &fakeAPI{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failure", http.StatusInternalServerError)
			return
		}
		fake.mu.Lock()
		fake.reqs = append(fake.reqs, recordedRequest{
			Method:   r.Method,
			Path:     r.URL.Path,
			RawQuery: r.URL.RawQuery,
			Query:    r.URL.Query(),
			Header:   r.Header.Clone(),
			Body:     body,
		})
		fake.mu.Unlock()
		respond(w, r)
	}))
	t.Cleanup(fake.server.Close)
	c, err := client.New(client.Config{BaseURL: fake.server.URL, Token: testToken})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	return c, fake
}

func (f *fakeAPI) snapshot() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRequest, len(f.reqs))
	copy(out, f.reqs)
	return out
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func newTestMCPServer(t *testing.T, c *client.Client, version, instructions string, stderr io.Writer) *Server {
	t.Helper()
	s, err := New(Config{
		Client:       c,
		Version:      version,
		Instructions: instructions,
		Stderr:       stderr,
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	return s
}

func runServer(t *testing.T, s *Server, input string) ([]map[string]json.RawMessage, []string) {
	t.Helper()
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var responses []map[string]json.RawMessage
	var rawLines []string
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			t.Fatalf("unexpected blank stdout line")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("stdout line is not JSON: %q: %v", line, err)
		}
		if string(obj["jsonrpc"]) != `"2.0"` {
			t.Fatalf("stdout line jsonrpc = %s, want \"2.0\": %s", obj["jsonrpc"], line)
		}
		rawLines = append(rawLines, line)
		responses = append(responses, obj)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan output: %v", err)
	}
	return responses, rawLines
}

func decodeRaw(t *testing.T, raw []byte) any {
	t.Helper()
	value, err := decodeJSONValue(raw)
	if err != nil {
		t.Fatalf("decode JSON %q: %v", string(raw), err)
	}
	return value
}

func resultMap(t *testing.T, resp map[string]json.RawMessage) map[string]any {
	t.Helper()
	raw, ok := resp["result"]
	if !ok {
		t.Fatalf("response missing result: %v", resp)
	}
	value := decodeRaw(t, raw)
	obj, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("result is %T, want object", value)
	}
	return obj
}

func errorInfo(t *testing.T, resp map[string]json.RawMessage) (code int, message string, data any) {
	t.Helper()
	raw, ok := resp["error"]
	if !ok {
		t.Fatalf("response missing error: %v", resp)
	}
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode error object: %v", err)
	}
	return parsed.Code, parsed.Message, parsed.Data
}

func extractToolResult(t *testing.T, resp map[string]json.RawMessage) (isError bool, text string) {
	t.Helper()
	result := resultMap(t, resp)
	contentValue, ok := result["content"].([]any)
	if !ok || len(contentValue) != 1 {
		t.Fatalf("content = %#v, want one item", result["content"])
	}
	item, ok := contentValue[0].(map[string]any)
	if !ok {
		t.Fatalf("content[0] = %T, want object", contentValue[0])
	}
	if item["type"] != "text" {
		t.Fatalf("content[0].type = %v, want text", item["type"])
	}
	text, ok = item["text"].(string)
	if !ok {
		t.Fatalf("content[0].text = %T, want string", item["text"])
	}
	isError, ok = result["isError"].(bool)
	if !ok {
		t.Fatalf("isError = %T, want bool", result["isError"])
	}
	return isError, text
}

func normalizeJSON(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %#v: %v", v, err)
	}
	return decodeRaw(t, data)
}

func toolCallLine(t *testing.T, name string, args any) string {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	return string(line) + "\n"
}

func TestDefaultProjectIDIsInjectedWhenOmitted(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[],"citations":[]}`)
	})
	s, err := New(Config{
		Client:           c,
		Version:          "test-1.0",
		Instructions:     "",
		DefaultProjectID: "prj_auto",
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	responses, _ := runServer(t, s, toolCallLine(t, "corvo_context", map[string]any{"query": "auto"}))
	if len(responses) != 1 {
		t.Fatalf("got %d responses, want 1", len(responses))
	}
	reqs := fake.snapshot()
	if len(reqs) != 1 || reqs[0].Path != "/v1/projects/prj_auto/context-bundle" {
		t.Fatalf("requests = %+v, want auto project context call", reqs)
	}

	c2, fake2 := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[],"citations":[]}`)
	})
	s2, err := New(Config{Client: c2, Version: "test-1.0", DefaultProjectID: "prj_auto"})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	_, _ = runServer(t, s2, toolCallLine(t, "corvo_context", map[string]any{"project_id": "prj_explicit", "query": "x"}))
	reqs2 := fake2.snapshot()
	if len(reqs2) != 1 || reqs2[0].Path != "/v1/projects/prj_explicit/context-bundle" {
		t.Fatalf("explicit project not honored: %+v", reqs2)
	}
}

func TestInitializePingNotificationsAndIDs(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP call %s %s", r.Method, r.URL.Path)
	})
	s := newTestMCPServer(t, c, "test-1.0", "Use Corvo.", nil)

	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"abc","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2.5,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/custom","params":{"x":1}}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"corvo_context","arguments":{"project_id":"prj_1"}}}`,
		`{not json`,
		`[1,2]`,
		`{"jsonrpc":"1.0","id":9,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":10,"method":7}`,
		`{"jsonrpc":"2.0","id":"m1","method":"foo/bar"}`,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`,
	}
	responses, rawLines := runServer(t, s, strings.Join(lines, "\n")+"\n")
	if len(responses) != 10 {
		t.Fatalf("got %d responses, want 10: %v", len(responses), rawLines)
	}
	if fake.count() != 0 {
		t.Fatalf("unexpected HTTP requests: %d", fake.count())
	}

	if string(responses[0]["id"]) != "1" {
		t.Fatalf("initialize id = %s, want 1", responses[0]["id"])
	}
	initResult := resultMap(t, responses[0])
	if initResult["protocolVersion"] != "2025-03-26" {
		t.Fatalf("protocolVersion = %v, want echoed 2025-03-26", initResult["protocolVersion"])
	}
	capabilities := initResult["capabilities"].(map[string]any)
	toolsCap := capabilities["tools"].(map[string]any)
	if toolsCap["listChanged"] != false {
		t.Fatalf("listChanged = %v, want false", toolsCap["listChanged"])
	}
	serverInfo := initResult["serverInfo"].(map[string]any)
	if serverInfo["name"] != "corvo-mcp" || serverInfo["version"] != "test-1.0" {
		t.Fatalf("serverInfo = %#v", serverInfo)
	}
	if initResult["instructions"] != "Use Corvo." {
		t.Fatalf("instructions = %v", initResult["instructions"])
	}

	pingIDs := []string{`"abc"`, "2.5", "null"}
	for i, wantID := range pingIDs {
		resp := responses[1+i]
		if string(resp["id"]) != wantID {
			t.Fatalf("ping response %d id = %s, want %s", i, resp["id"], wantID)
		}
		if result := resultMap(t, resp); len(result) != 0 {
			t.Fatalf("ping result = %#v, want empty object", result)
		}
	}

	errorExpectations := []struct {
		index int
		code  int
		id    string
	}{
		{4, codeParseError, "null"},
		{5, codeInvalidRequest, "null"},
		{6, codeInvalidRequest, "9"},
		{7, codeInvalidRequest, "10"},
		{8, codeMethodNotFound, `"m1"`},
		{9, codeInvalidRequest, "null"},
	}
	for _, want := range errorExpectations {
		resp := responses[want.index]
		code, message, _ := errorInfo(t, resp)
		if code != want.code {
			t.Fatalf("response %d code = %d (%s), want %d", want.index, code, message, want.code)
		}
		if strings.TrimSpace(message) == "" {
			t.Fatalf("response %d has empty error message", want.index)
		}
		if string(resp["id"]) != want.id {
			t.Fatalf("response %d id = %s, want %s", want.index, resp["id"], want.id)
		}
	}
}

func TestInitializeProtocolVersionFallbackAndDefaultVersion(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "", "", nil)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"   "}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
	}, "\n") + "\n"
	responses, _ := runServer(t, s, input)
	if len(responses) != 4 {
		t.Fatalf("got %d responses, want 4", len(responses))
	}
	wantVersions := []string{"2025-06-18", "2025-06-18", "2025-06-18", "2025-11-25"}
	for i, want := range wantVersions {
		result := resultMap(t, responses[i])
		if result["protocolVersion"] != want {
			t.Fatalf("response %d protocolVersion = %v, want %s", i, result["protocolVersion"], want)
		}
		info := result["serverInfo"].(map[string]any)
		if info["version"] != DefaultVersion {
			t.Fatalf("response %d version = %v, want %s", i, info["version"], DefaultVersion)
		}
		if result["instructions"] != "" {
			t.Fatalf("response %d instructions = %v, want empty string", i, result["instructions"])
		}
	}
}

func TestToolsListCatalog(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "0.1.0", "", nil)

	responses, _ := runServer(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	if len(responses) != 1 {
		t.Fatalf("got %d responses, want 1", len(responses))
	}
	if fake.count() != 0 {
		t.Fatalf("tools/list made HTTP calls")
	}
	result := resultMap(t, responses[0])
	toolsValue, ok := result["tools"].([]any)
	if !ok {
		t.Fatalf("tools = %T, want array", result["tools"])
	}
	if len(toolsValue) != 31 {
		t.Fatalf("tools count = %d, want 31", len(toolsValue))
	}

	wantRequired := map[string][]string{
		"corvo_context":                {"project_id"},
		"corvo_search":                 {"project_id", "query"},
		"corvo_memory_get":             {"project_id", "key"},
		"corvo_memory_store":           {"project_id", "key", "content", "rationale"},
		"corvo_workflow_get":           {"project_id"},
		"corvo_workflow_set":           {"project_id", "name", "definition"},
		"corvo_task_list":              {"project_id"},
		"corvo_task_create":            {"project_id", "title"},
		"corvo_task_claim":             {"project_id"},
		"corvo_task_transition":        {"project_id", "task_id", "to_status"},
		"corvo_task_renew":             {"project_id", "task_id", "lease_id", "ttl_seconds"},
		"corvo_task_handoff":           {"project_id", "task_id", "lease_id", "outcome", "summary", "evidence"},
		"corvo_capture":                {"project_id", "source", "kind", "summary", "content"},
		"corvo_feedback":               {"project_id", "target_type", "target_id", "outcome", "note"},
		"corvo_mistake":                {"project_id", "root_cause", "correction", "recurrence_trigger", "verification"},
		"corvo_mistake_status":         {"mistake_id", "status"},
		"corvo_lesson_propose":         {"project_id", "title", "rule", "condition", "evidence"},
		"corvo_instructions_effective": {},
		"corvo_lessons_active":         {},
		"corvo_captures_list":          {"project_id"},
		"corvo_lessons_proposed":       {},
		"corvo_mistakes_list":          {"project_id"},
		"corvo_feedback_list":          {"project_id"},
		"corvo_confirmation_request":   {"action_type", "action_digest", "target_type", "target_id", "target_version", "execution_mode"},
		"corvo_code_status":            {},
		"corvo_code_symbols":           {},
		"corvo_code_find_symbol":       {"query"},
		"corvo_code_references":        {"path"},
		"corvo_code_definition":        {"path"},
		"corvo_code_hover":             {"path"},
		"corvo_code_diagnostics":       {"path"},
	}
	seen := map[string]bool{}
	for _, itemValue := range toolsValue {
		tool, ok := itemValue.(map[string]any)
		if !ok {
			t.Fatalf("tool = %T, want object", itemValue)
		}
		name, _ := tool["name"].(string)
		if name == "" {
			t.Fatalf("tool missing name: %#v", tool)
		}
		if seen[name] {
			t.Fatalf("duplicate tool %q", name)
		}
		seen[name] = true
		required, ok := wantRequired[name]
		if !ok {
			t.Fatalf("unexpected tool %q", name)
		}
		if strings.TrimSpace(tool["description"].(string)) == "" {
			t.Fatalf("tool %q has empty description", name)
		}
		schema, ok := tool["inputSchema"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q inputSchema is %T", name, tool["inputSchema"])
		}
		if schema["type"] != "object" {
			t.Fatalf("tool %q schema type = %v", name, schema["type"])
		}
		if schema["additionalProperties"] != false {
			t.Fatalf("tool %q schema additionalProperties = %v", name, schema["additionalProperties"])
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q properties = %T", name, schema["properties"])
		}
		reqList, ok := schema["required"].([]any)
		if !ok {
			t.Fatalf("tool %q required = %T", name, schema["required"])
		}
		gotRequired := []string{}
		for _, r := range reqList {
			field, ok := r.(string)
			if !ok {
				t.Fatalf("tool %q required entry = %T", name, r)
			}
			if _, exists := props[field]; !exists {
				t.Fatalf("tool %q required field %q not in properties", name, field)
			}
			gotRequired = append(gotRequired, field)
		}
		if !reflect.DeepEqual(gotRequired, required) {
			t.Fatalf("tool %q required = %v, want %v", name, gotRequired, required)
		}
		for field := range props {
			prop, ok := props[field].(map[string]any)
			if !ok || prop["type"] == nil {
				t.Fatalf("tool %q property %q has invalid schema: %#v", name, field, props[field])
			}
		}
	}
	if len(seen) != len(wantRequired) {
		t.Fatalf("tools seen = %d, want %d", len(seen), len(wantRequired))
	}

	// Spot-check enum and array schema constraints advertised to clients.
	byName := map[string]map[string]any{}
	for _, itemValue := range toolsValue {
		tool := itemValue.(map[string]any)
		byName[tool["name"].(string)] = tool
	}
	searchSchema := byName["corvo_search"]["inputSchema"].(map[string]any)
	searchProps := searchSchema["properties"].(map[string]any)
	modeEnum := searchProps["mode"].(map[string]any)["enum"].([]any)
	if !reflect.DeepEqual(modeEnum, []any{"hybrid", "lexical", "vector"}) {
		t.Fatalf("search mode enum = %v", modeEnum)
	}
	contextProps := byName["corvo_context"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	responseFormatEnum := contextProps["response_format"].(map[string]any)["enum"].([]any)
	if !reflect.DeepEqual(responseFormatEnum, []any{"full", "compact"}) {
		t.Fatalf("context response_format enum = %v", responseFormatEnum)
	}
	feedbackOutcome := byName["corvo_feedback"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["outcome"].(map[string]any)["enum"]
	if !reflect.DeepEqual(feedbackOutcome, []any{"accepted", "rejected", "corrected"}) {
		t.Fatalf("feedback outcome enum = %v", feedbackOutcome)
	}
	captureSource := byName["corvo_capture"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["source"].(map[string]any)["enum"]
	if !reflect.DeepEqual(captureSource, []any{"manual", "automatic", "mcp", "cli", "hook", "task", "session"}) {
		t.Fatalf("capture source enum = %v", captureSource)
	}
	evidence := byName["corvo_task_handoff"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["evidence"].(map[string]any)
	if evidence["type"] != "array" || fmt.Sprint(evidence["minItems"]) != "1" {
		t.Fatalf("handoff evidence schema = %#v", evidence)
	}
	memoryStoreProps := byName["corvo_memory_store"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"forced", "force"} {
		prop, ok := memoryStoreProps[field].(map[string]any)
		if !ok || prop["type"] != "boolean" {
			t.Fatalf("memory_store %s schema = %#v, want boolean property", field, memoryStoreProps[field])
		}
	}
	claimProps := byName["corvo_task_claim"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	ttlProp := claimProps["lease_ttl_seconds"].(map[string]any)
	if fmt.Sprint(ttlProp["default"]) != "60" || fmt.Sprint(ttlProp["minimum"]) != "1" || fmt.Sprint(ttlProp["maximum"]) != "86400" {
		t.Fatalf("task_claim lease_ttl_seconds schema = %#v, want default 60 and range 1..86400", ttlProp)
	}
	linkKindProp := memoryStoreProps["links"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["to_kind"].(map[string]any)
	wantKinds := []any{"memory", "task", "handoff", "file", "symbol", "service", "artifact"}
	if !reflect.DeepEqual(linkKindProp["enum"], wantKinds) {
		t.Fatalf("memory_store link to_kind enum = %v, want %v", linkKindProp["enum"], wantKinds)
	}
	mistakeProps := byName["corvo_mistake"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	mistakeScope := mistakeProps["scope"].(map[string]any)["enum"]
	if !reflect.DeepEqual(mistakeScope, []any{"project", "workspace", "org"}) {
		t.Fatalf("mistake scope enum = %v, want project/workspace/org", mistakeScope)
	}
}

func TestDefaultProjectIDMakesProjectArgumentOptional(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[],"citations":[]}`)
	})
	s, err := New(Config{
		Client:           c,
		Version:          "test-1.0",
		Instructions:     "Use Corvo.",
		DefaultProjectID: "prj_auto",
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}

	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
		toolCallLine(t, "corvo_context", map[string]any{"query": "auto"})
	responses, _ := runServer(t, s, input)
	if len(responses) != 3 {
		t.Fatalf("responses = %d, want 3", len(responses))
	}
	initResult := resultMap(t, responses[0])
	instructions, _ := initResult["instructions"].(string)
	if !strings.Contains(instructions, "prj_auto") || !strings.Contains(instructions, "default") {
		t.Fatalf("initialize instructions = %q, want default project note", instructions)
	}

	toolsValue := resultMap(t, responses[1])["tools"].([]any)
	var contextTool map[string]any
	for _, item := range toolsValue {
		tool := item.(map[string]any)
		if tool["name"] == "corvo_context" {
			contextTool = tool
			break
		}
	}
	if contextTool == nil {
		t.Fatal("corvo_context tool not found")
	}
	schema := contextTool["inputSchema"].(map[string]any)
	required := schema["required"].([]any)
	for _, item := range required {
		if item == "project_id" {
			t.Fatalf("project_id must be optional when DefaultProjectID is set: %v", required)
		}
	}
	prop := schema["properties"].(map[string]any)["project_id"].(map[string]any)
	if !strings.Contains(fmt.Sprint(prop["description"]), "prj_auto") {
		t.Fatalf("project_id description = %v, want default project id", prop["description"])
	}

	if isError, text := extractToolResult(t, responses[2]); isError {
		t.Fatalf("corvo_context without project_id returned isError=true: %s", text)
	}
	reqs := fake.snapshot()
	if len(reqs) != 1 || reqs[0].Path != "/v1/projects/prj_auto/context-bundle" {
		t.Fatalf("requests = %+v, want default project injected", reqs)
	}
}

func TestWorkflowToolsCallWorkflowEndpoints(t *testing.T) {
	definition := map[string]any{
		"initial_state": "todo",
		"states":        []any{map[string]any{"name": "todo"}, map[string]any{"name": "done"}},
		"transitions":   []any{map[string]any{"from": "todo", "to": "done"}},
	}
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"wf_1","version":1}`)
	})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)
	input := toolCallLine(t, "corvo_workflow_get", map[string]any{"project_id": "prj_1"}) +
		toolCallLine(t, "corvo_workflow_set", map[string]any{"project_id": "prj_1", "name": "Default", "definition": definition})
	responses, _ := runServer(t, s, input)
	if len(responses) != 2 {
		t.Fatalf("responses = %d, want 2", len(responses))
	}
	for i, resp := range responses {
		if isError, text := extractToolResult(t, resp); isError {
			t.Fatalf("response %d isError=true: %s", i, text)
		}
	}
	reqs := fake.snapshot()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if reqs[0].Method != http.MethodGet || reqs[0].Path != "/v1/projects/prj_1/workflow" {
		t.Fatalf("workflow_get request = %+v", reqs[0])
	}
	if reqs[1].Method != http.MethodPut || reqs[1].Path != "/v1/projects/prj_1/workflow" {
		t.Fatalf("workflow_set request = %+v", reqs[1])
	}
	var body map[string]any
	if err := json.Unmarshal(reqs[1].Body, &body); err != nil {
		t.Fatalf("decode workflow_set body: %v", err)
	}
	if body["name"] != "Default" || body["definition"] == nil {
		t.Fatalf("workflow_set body = %#v", body)
	}
}

func TestToolsCallAllToolsExactRequests(t *testing.T) {
	linksArgs := []any{
		map[string]any{"to_kind": "memory", "to_ref": "other-key", "relation": "supports", "evidence": "log:42"},
	}
	linksBody := []any{
		map[string]any{"to_kind": "memory", "to_ref": "other-key", "relation": "supports", "evidence": "log:42"},
	}

	cases := []struct {
		name         string
		tool         string
		args         map[string]any
		wantMethod   string
		wantPath     string
		wantQuery    url.Values
		wantBody     map[string]any
		responseBody string
	}{
		{
			name:         "context",
			tool:         "corvo_context",
			args:         map[string]any{"project_id": "prj_1", "query": "hello world", "budget_tokens": 500, "max_memory_snippets": 3},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/context-bundle",
			wantBody:     map[string]any{"query": "hello world", "budget_tokens": 500, "max_memory_snippets": 3},
			responseBody: `{"instructions":[],"lessons":[],"citations":[],"used_tokens":12,"budget_tokens":500,"truncated":false,"degraded":false}`,
		},
		{
			name:         "context_compact",
			tool:         "corvo_context",
			args:         map[string]any{"project_id": "prj_1", "query": "hello world", "response_format": "compact"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/context-bundle",
			wantBody:     map[string]any{"query": "hello world", "response_format": "compact"},
			responseBody: `{"instructions":[],"lessons":[],"citations":[],"used_tokens":12,"budget_tokens":1000,"truncated":false,"degraded":false,"payload_tokens_estimate":50}`,
		},
		{
			name:         "context_full_response_format",
			tool:         "corvo_context",
			args:         map[string]any{"project_id": "prj_1", "query": "hello world", "response_format": "full"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/context-bundle",
			wantBody:     map[string]any{"query": "hello world", "response_format": "full"},
			responseBody: `{"instructions":[],"lessons":[],"citations":[],"used_tokens":12,"budget_tokens":1000,"truncated":false,"degraded":false}`,
		},
		{
			name:         "search",
			tool:         "corvo_search",
			args:         map[string]any{"project_id": "prj_1", "query": "find things", "limit": 5, "mode": "lexical"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/search",
			wantBody:     map[string]any{"query": "find things", "limit": 5, "mode": "lexical"},
			responseBody: `{"hits":[],"mode":"lexical","degraded":false}`,
		},
		{
			name:         "search_include_content_true",
			tool:         "corvo_search",
			args:         map[string]any{"project_id": "prj_1", "query": "find things", "include_content": true},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/search",
			wantBody:     map[string]any{"query": "find things", "include_content": true},
			responseBody: `{"hits":[],"mode":"hybrid","degraded":false}`,
		},
		{
			name:         "search_include_content_false",
			tool:         "corvo_search",
			args:         map[string]any{"project_id": "prj_1", "query": "find things", "include_content": false},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/search",
			wantBody:     map[string]any{"query": "find things", "include_content": false},
			responseBody: `{"hits":[],"mode":"hybrid","degraded":false}`,
		},
		{
			name:         "memory_get",
			tool:         "corvo_memory_get",
			args:         map[string]any{"project_id": "prj_1", "key": "architecture/db"},
			wantMethod:   http.MethodGet,
			wantPath:     "/v1/projects/prj_1/memories/by-key",
			wantQuery:    url.Values{"key": {"architecture/db"}},
			responseBody: `{"id":"mem_1","key":"architecture/db","content":"use postgres"}`,
		},
		{
			name: "memory_store_full",
			tool: "corvo_memory_store",
			args: map[string]any{
				"project_id":           "prj_1",
				"key":                  "architecture/db",
				"content":              "use surrealdb",
				"rationale":            "approved design",
				"digest":               "sha256:abc",
				"expected_parent_hash": "parent-hash-1",
				"force":                true,
				"links":                linksArgs,
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/memories",
			wantBody: map[string]any{
				"key":                  "architecture/db",
				"content":              "use surrealdb",
				"rationale":            "approved design",
				"digest":               "sha256:abc",
				"expected_parent_hash": "parent-hash-1",
				"forced":               true,
				"links":                linksBody,
			},
			responseBody: `{"memory":{},"revision":{},"created":true,"links":[]}`,
		},
		{
			name: "memory_store_forced_canonical",
			tool: "corvo_memory_store",
			args: map[string]any{
				"project_id": "prj_1",
				"key":        "canonical/key",
				"content":    "v",
				"rationale":  "r",
				"forced":     true,
			},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/memories",
			wantBody:     map[string]any{"key": "canonical/key", "content": "v", "rationale": "r", "forced": true},
			responseBody: `{"memory":{},"revision":{},"created":true,"links":[]}`,
		},
		{
			name: "memory_store_skip_redaction_true",
			tool: "corvo_memory_store",
			args: map[string]any{
				"project_id":     "prj_1",
				"key":            "docs/ingested",
				"content":        "token=documented-example-value",
				"rationale":      "trusted documentation ingestion",
				"skip_redaction": true,
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/memories",
			wantBody: map[string]any{
				"key":            "docs/ingested",
				"content":        "token=documented-example-value",
				"rationale":      "trusted documentation ingestion",
				"skip_redaction": true,
			},
			responseBody: `{"memory":{},"revision":{},"created":true,"links":[]}`,
		},
		{
			name: "memory_store_skip_redaction_false",
			tool: "corvo_memory_store",
			args: map[string]any{
				"project_id":     "prj_1",
				"key":            "docs/redacted",
				"content":        "token=documented-example-value",
				"rationale":      "default redaction",
				"skip_redaction": false,
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/memories",
			wantBody: map[string]any{
				"key":            "docs/redacted",
				"content":        "token=documented-example-value",
				"rationale":      "default redaction",
				"skip_redaction": false,
			},
			responseBody: `{"memory":{},"revision":{},"created":true,"links":[]}`,
		},
		{
			name:         "task_list",
			tool:         "corvo_task_list",
			args:         map[string]any{"project_id": "prj_1", "status": "in_progress", "assignee_principal_id": "prn_agent", "parent_task_id": "tsk_parent"},
			wantMethod:   http.MethodGet,
			wantPath:     "/v1/projects/prj_1/tasks",
			wantQuery:    url.Values{"status": {"in_progress"}, "assignee_principal_id": {"prn_agent"}, "parent_task_id": {"tsk_parent"}},
			responseBody: `{"tasks":[]}`,
		},
		{
			name: "task_create",
			tool: "corvo_task_create",
			args: map[string]any{
				"project_id":            "prj_1",
				"title":                 "Build MCP",
				"description":           "Implement stdio server",
				"priority":              3,
				"parent_task_id":        "tsk_parent",
				"assignee_principal_id": "prn_agent",
				"due_at":                "2026-12-20T10:00:00Z",
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/tasks",
			wantBody: map[string]any{
				"title":                 "Build MCP",
				"description":           "Implement stdio server",
				"priority":              3,
				"parent_task_id":        "tsk_parent",
				"assignee_principal_id": "prn_agent",
				"due_at":                "2026-12-20T10:00:00Z",
			},
			responseBody: `{"id":"tsk_1","status":"todo"}`,
		},
		{
			name:         "task_claim_default_ttl",
			tool:         "corvo_task_claim",
			args:         map[string]any{"project_id": "prj_1"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/tasks/claim",
			wantBody:     map[string]any{"lease_ttl_seconds": 60},
			responseBody: `{"id":"tsk_1","lease_id":"lease_1"}`,
		},
		{
			name:         "task_claim_explicit",
			tool:         "corvo_task_claim",
			args:         map[string]any{"project_id": "prj_1", "task_id": "tsk_9", "lease_ttl_seconds": 120},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/tasks/claim",
			wantBody:     map[string]any{"task_id": "tsk_9", "lease_ttl_seconds": 120},
			responseBody: `{"id":"tsk_9","lease_id":"lease_2"}`,
		},
		{
			name:         "task_transition",
			tool:         "corvo_task_transition",
			args:         map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "to_status": "done", "lease_id": "lease_1", "rationale": "finished"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/tasks/tsk_1/transition",
			wantBody:     map[string]any{"to_status": "done", "lease_id": "lease_1", "rationale": "finished"},
			responseBody: `{"id":"tsk_1","status":"done"}`,
		},
		{
			name:         "task_renew",
			tool:         "corvo_task_renew",
			args:         map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lease_1", "ttl_seconds": 120},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/tasks/tsk_1/lease/renew",
			wantBody:     map[string]any{"lease_id": "lease_1", "ttl_seconds": 120},
			responseBody: `{"id":"tsk_1","lease_id":"lease_1"}`,
		},
		{
			name: "task_handoff",
			tool: "corvo_task_handoff",
			args: map[string]any{
				"project_id": "prj_1",
				"task_id":    "tsk_1",
				"lease_id":   "lease_1",
				"outcome":    "completed",
				"summary":    "all tests pass",
				"evidence":   []any{"log:1", "test:2"},
				"complete":   true,
				"to_status":  "done",
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/tasks/tsk_1/handoffs",
			wantBody: map[string]any{
				"lease_id":  "lease_1",
				"outcome":   "completed",
				"summary":   "all tests pass",
				"evidence":  []any{"log:1", "test:2"},
				"complete":  true,
				"to_status": "done",
			},
			responseBody: `{"id":"hof_1","task_id":"tsk_1","evidence":["log:1","test:2"]}`,
		},
		{
			name: "capture",
			tool: "corvo_capture",
			args: map[string]any{
				"project_id": "prj_1",
				"source":     "mcp",
				"kind":       "observation",
				"summary":    "test run",
				"content":    "all green",
				"metadata":   map[string]any{"url": "https://example.test/x", "count": 2},
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/captures",
			wantBody: map[string]any{
				"source":   "mcp",
				"kind":     "observation",
				"summary":  "test run",
				"content":  "all green",
				"metadata": map[string]any{"url": "https://example.test/x", "count": 2},
			},
			responseBody: `{"event":{"id":"cap_1"},"deduplicated":false,"redacted":false}`,
		},
		{
			name:         "feedback",
			tool:         "corvo_feedback",
			args:         map[string]any{"project_id": "prj_1", "target_type": "memory", "target_id": "mem_1", "outcome": "corrected", "note": "fix wording"},
			wantMethod:   http.MethodPost,
			wantPath:     "/v1/projects/prj_1/feedback",
			wantBody:     map[string]any{"target_type": "memory", "target_id": "mem_1", "outcome": "corrected", "note": "fix wording"},
			responseBody: `{"id":"fbk_1","outcome":"corrected"}`,
		},
		{
			name: "mistake",
			tool: "corvo_mistake",
			args: map[string]any{
				"project_id":         "prj_1",
				"task_id":            "tsk_1",
				"run_id":             "run_1",
				"root_cause":         "wrong assumption",
				"correction":         "verify schema first",
				"recurrence_trigger": "schema changed",
				"verification":       "ran tests",
				"scope":              "project",
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/mistakes",
			wantBody: map[string]any{
				"task_id":            "tsk_1",
				"run_id":             "run_1",
				"root_cause":         "wrong assumption",
				"correction":         "verify schema first",
				"recurrence_trigger": "schema changed",
				"verification":       "ran tests",
				"scope":              "project",
			},
			responseBody: `{"id":"mst_1","status":"open"}`,
		},
		{
			name:         "mistake_status",
			tool:         "corvo_mistake_status",
			args:         map[string]any{"mistake_id": "mst_1", "status": "resolved"},
			wantMethod:   http.MethodPatch,
			wantPath:     "/v1/mistakes/mst_1/status",
			wantBody:     map[string]any{"status": "resolved"},
			responseBody: `{"id":"mst_1","status":"resolved"}`,
		},
		{
			name: "lesson_propose",
			tool: "corvo_lesson_propose",
			args: map[string]any{
				"project_id": "prj_1",
				"title":      "Verify source before acting",
				"rule":       "Read the canonical source first.",
				"condition":  "when a snippet is insufficient",
				"evidence":   []any{"docs/key", "test:ok"},
				"scope":      "project",
				"expires_at": "2026-12-20T00:00:00Z",
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/projects/prj_1/lessons",
			wantBody: map[string]any{
				"title":      "Verify source before acting",
				"rule":       "Read the canonical source first.",
				"condition":  "when a snippet is insufficient",
				"evidence":   []any{"docs/key", "test:ok"},
				"scope":      "project",
				"expires_at": "2026-12-20T00:00:00Z",
			},
			responseBody: `{"id":"les_1","status":"proposed"}`,
		},
		{
			name:         "instructions_effective",
			tool:         "corvo_instructions_effective",
			args:         map[string]any{"workspace_id": "wsp_1", "project_id": "prj_1"},
			wantMethod:   http.MethodGet,
			wantPath:     "/v1/instructions/effective",
			wantQuery:    url.Values{"workspace_id": {"wsp_1"}, "project_id": {"prj_1"}},
			responseBody: `{"instructions":[]}`,
		},
		{
			name:         "lessons_active",
			tool:         "corvo_lessons_active",
			args:         map[string]any{"workspace_id": "wsp_1"},
			wantMethod:   http.MethodGet,
			wantPath:     "/v1/lessons/active",
			wantQuery:    url.Values{"workspace_id": {"wsp_1"}},
			responseBody: `{"lessons":[]}`,
		},
		{
			name: "confirmation_request",
			tool: "corvo_confirmation_request",
			args: map[string]any{
				"workspace_id":   "wsp_1",
				"project_id":     "prj_1",
				"action_type":    "delete_memory",
				"action_digest":  "sha256:deadbeef",
				"target_type":    "memory",
				"target_id":      "mem_1",
				"target_version": "3",
				"execution_mode": "interactive",
				"mode_source":    "declared",
				"expires_at":     "2026-12-18T00:00:00Z",
			},
			wantMethod: http.MethodPost,
			wantPath:   "/v1/confirmations",
			wantBody: map[string]any{
				"workspace_id":   "wsp_1",
				"project_id":     "prj_1",
				"action_type":    "delete_memory",
				"action_digest":  "sha256:deadbeef",
				"target_type":    "memory",
				"target_id":      "mem_1",
				"target_version": "3",
				"execution_mode": "interactive",
				"mode_source":    "declared",
				"expires_at":     "2026-12-18T00:00:00Z",
			},
			responseBody: `{"id":"cfm_1","state":"awaiting_confirmation","requires_blocking":true,"review_state":null}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.responseBody)
			})
			s := newTestMCPServer(t, c, "test-1.0", "", nil)
			responses, rawLines := runServer(t, s, toolCallLine(t, tc.tool, tc.args))
			if len(responses) != 1 {
				t.Fatalf("got %d responses, want 1", len(responses))
			}
			if strings.Contains(strings.Join(rawLines, "\n"), testToken) {
				t.Fatalf("protocol output leaked token")
			}
			if string(responses[0]["id"]) != "1" {
				t.Fatalf("id = %s, want 1", responses[0]["id"])
			}
			isError, text := extractToolResult(t, responses[0])
			if isError {
				t.Fatalf("tool returned isError=true: %s", text)
			}
			if !reflect.DeepEqual(normalizeJSON(t, decodeRaw(t, []byte(text))), normalizeJSON(t, decodeRaw(t, []byte(tc.responseBody)))) {
				t.Fatalf("tool text = %s, want response %s", text, tc.responseBody)
			}

			reqs := fake.snapshot()
			if len(reqs) != 1 {
				t.Fatalf("got %d HTTP requests, want 1", len(reqs))
			}
			req := reqs[0]
			if req.Method != tc.wantMethod {
				t.Fatalf("method = %s, want %s", req.Method, tc.wantMethod)
			}
			if req.Path != tc.wantPath {
				t.Fatalf("path = %s, want %s", req.Path, tc.wantPath)
			}
			wantQuery := ""
			if tc.wantQuery != nil {
				wantQuery = tc.wantQuery.Encode()
			}
			if req.Query.Encode() != wantQuery {
				t.Fatalf("query = %q, want %q", req.Query.Encode(), wantQuery)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer "+testToken {
				t.Fatalf("Authorization = %q, want bearer test token", got)
			}
			reqID := req.Header.Get("X-Request-ID")
			if !id.Valid(id.PrefixRequest, reqID) {
				t.Fatalf("X-Request-ID = %q, want valid req_ id", reqID)
			}
			if tc.wantBody != nil {
				if got := req.Header.Get("Content-Type"); got != "application/json" {
					t.Fatalf("Content-Type = %q, want application/json", got)
				}
				actualBody := decodeRaw(t, req.Body)
				if !reflect.DeepEqual(normalizeJSON(t, actualBody), normalizeJSON(t, tc.wantBody)) {
					t.Fatalf("body = %s, want %#v", string(req.Body), tc.wantBody)
				}
			} else {
				if len(req.Body) != 0 {
					t.Fatalf("body = %s, want empty", string(req.Body))
				}
				if got := req.Header.Get("Content-Type"); got != "" {
					t.Fatalf("Content-Type = %q, want empty", got)
				}
			}
		})
	}
}

func TestMemoryStoreDoesNotInjectForce(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"memory":{},"revision":{},"created":true,"links":[]}`)
	})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)
	args := map[string]any{"project_id": "prj_1", "key": "k", "content": "v", "rationale": "r"}
	responses, _ := runServer(t, s, toolCallLine(t, "corvo_memory_store", args))
	isError, text := extractToolResult(t, responses[0])
	if isError {
		t.Fatalf("isError=true: %s", text)
	}
	reqs := fake.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	body, ok := decodeRaw(t, reqs[0].Body).(map[string]any)
	if !ok {
		t.Fatalf("body is not an object: %s", reqs[0].Body)
	}
	for _, forbidden := range []string{"forced", "force", "links", "digest", "expected_parent_hash", "skip_redaction"} {
		if _, exists := body[forbidden]; exists {
			t.Fatalf("body unexpectedly contains %q: %s", forbidden, reqs[0].Body)
		}
	}
}

func TestAPIErrorMappedToToolResult(t *testing.T) {
	errorBody := `{"error":{"code":"stale_revision","message":"memory key changed","details":{"key":"k","current_hash":"h2","expected_parent_hash":"h1","diff":[{"op":"-","line":"old"},{"op":"+","line":"new"}]},"retryable":false,"request_id":"req_server_123"}}`
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, errorBody)
	})
	var stderr bytes.Buffer
	s := newTestMCPServer(t, c, "test-1.0", "", &stderr)

	args := map[string]any{"project_id": "prj_1", "key": "k", "content": "new", "rationale": "update", "expected_parent_hash": "h1"}
	responses, rawLines := runServer(t, s, toolCallLine(t, "corvo_memory_store", args))
	if len(responses) != 1 {
		t.Fatalf("got %d responses, want 1", len(responses))
	}
	isError, text := extractToolResult(t, responses[0])
	if !isError {
		t.Fatalf("isError = false, want true; text=%s", text)
	}
	decoded := decodeRaw(t, []byte(text)).(map[string]any)
	errObj, ok := decoded["error"].(map[string]any)
	if !ok {
		t.Fatalf("error payload missing error object: %s", text)
	}
	if errObj["code"] != "stale_revision" {
		t.Fatalf("code = %v, want stale_revision", errObj["code"])
	}
	if errObj["message"] != "memory key changed" {
		t.Fatalf("message = %v", errObj["message"])
	}
	if errObj["retryable"] != false {
		t.Fatalf("retryable = %v, want false", errObj["retryable"])
	}
	if errObj["request_id"] != "req_server_123" {
		t.Fatalf("request_id = %v, want req_server_123", errObj["request_id"])
	}
	if fmt.Sprint(errObj["status"]) != "409" {
		t.Fatalf("status = %v, want 409", errObj["status"])
	}
	wantDetails := map[string]any{
		"key":                  "k",
		"current_hash":         "h2",
		"expected_parent_hash": "h1",
		"diff": []any{
			map[string]any{"op": "-", "line": "old"},
			map[string]any{"op": "+", "line": "new"},
		},
	}
	if !reflect.DeepEqual(normalizeJSON(t, errObj["details"]), normalizeJSON(t, wantDetails)) {
		t.Fatalf("details = %#v, want %#v", errObj["details"], wantDetails)
	}
	if fake.count() != 1 {
		t.Fatalf("requests = %d, want 1", fake.count())
	}
	joined := strings.Join(rawLines, "\n") + text + stderr.String()
	if strings.Contains(joined, testToken) {
		t.Fatalf("token leaked in output or stderr")
	}
	if strings.Contains(joined, "Authorization") {
		t.Fatalf("Authorization header leaked")
	}
}

func TestNonAPIErrorMappedToInternalToolResult(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `not-json`)
	})
	var stderr bytes.Buffer
	s := newTestMCPServer(t, c, "test-1.0", "", &stderr)
	responses, rawLines := runServer(t, s, toolCallLine(t, "corvo_lessons_active", map[string]any{}))
	if len(responses) != 1 {
		t.Fatalf("got %d responses, want 1", len(responses))
	}
	isError, text := extractToolResult(t, responses[0])
	if !isError {
		t.Fatalf("isError = false, want true; text=%s", text)
	}
	decoded := decodeRaw(t, []byte(text)).(map[string]any)
	errObj := decoded["error"].(map[string]any)
	if errObj["code"] != "internal" {
		t.Fatalf("code = %v, want internal", errObj["code"])
	}
	if msg, _ := errObj["message"].(string); strings.TrimSpace(msg) == "" || strings.Contains(msg, testToken) {
		t.Fatalf("unsafe or empty internal message: %q", msg)
	}
	if errObj["retryable"] != false {
		t.Fatalf("retryable = %v, want false", errObj["retryable"])
	}
	if errObj["details"] != nil {
		t.Fatalf("details = %v, want nil", errObj["details"])
	}
	reqs := fake.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	reqID := reqs[0].Header.Get("X-Request-ID")
	if errObj["request_id"] != reqID || !id.Valid(id.PrefixRequest, reqID) {
		t.Fatalf("request_id = %v, header = %q", errObj["request_id"], reqID)
	}
	joined := strings.Join(rawLines, "\n") + text + stderr.String()
	if strings.Contains(joined, testToken) {
		t.Fatalf("token leaked in output or stderr")
	}
}

func TestToolsCallValidationErrors(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP call for invalid params: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)

	callParams := func(name string, args any) map[string]any {
		return map[string]any{"name": name, "arguments": args}
	}
	cases := []struct {
		name   string
		method string
		params any
	}{
		{name: "missing_required_project_id", method: "tools/call", params: callParams("corvo_context", map[string]any{})},
		{name: "wrong_type_priority", method: "tools/call", params: callParams("corvo_task_create", map[string]any{"project_id": "prj_1", "title": "T", "priority": "high"})},
		{name: "arguments_not_object", method: "tools/call", params: map[string]any{"name": "corvo_context", "arguments": "not-an-object"}},
		{name: "arguments_null", method: "tools/call", params: map[string]any{"name": "corvo_lessons_active", "arguments": nil}},
		{name: "missing_name", method: "tools/call", params: map[string]any{"arguments": map[string]any{}}},
		{name: "unknown_tool", method: "tools/call", params: callParams("corvo_unknown", map[string]any{})},
		{name: "unknown_argument", method: "tools/call", params: callParams("corvo_task_list", map[string]any{"project_id": "prj_1", "extra": true})},
		{name: "invalid_feedback_outcome", method: "tools/call", params: callParams("corvo_feedback", map[string]any{"project_id": "prj_1", "target_type": "memory", "target_id": "mem_1", "outcome": "maybe", "note": "n"})},
		{name: "invalid_capture_source", method: "tools/call", params: callParams("corvo_capture", map[string]any{"project_id": "prj_1", "source": "agent", "kind": "observation", "summary": "s", "content": "c"})},
		{name: "invalid_search_mode", method: "tools/call", params: callParams("corvo_search", map[string]any{"project_id": "prj_1", "query": "q", "mode": "fuzzy"})},
		{name: "invalid_context_response_format", method: "tools/call", params: callParams("corvo_context", map[string]any{"project_id": "prj_1", "response_format": "brief"})},
		{name: "handoff_missing_evidence", method: "tools/call", params: callParams("corvo_task_handoff", map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lease_1", "outcome": "done", "summary": "s"})},
		{name: "handoff_empty_evidence", method: "tools/call", params: callParams("corvo_task_handoff", map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lease_1", "outcome": "done", "summary": "s", "evidence": []any{}})},
		{name: "handoff_non_string_evidence", method: "tools/call", params: callParams("corvo_task_handoff", map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lease_1", "outcome": "done", "summary": "s", "evidence": []any{"ok", 7}})},
		{name: "handoff_blank_evidence", method: "tools/call", params: callParams("corvo_task_handoff", map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lease_1", "outcome": "done", "summary": "s", "evidence": []any{""}})},
		{name: "renew_zero_ttl", method: "tools/call", params: callParams("corvo_task_renew", map[string]any{"project_id": "prj_1", "task_id": "tsk_1", "lease_id": "lse_1", "ttl_seconds": 0})},
		{name: "mistake_status_invalid", method: "tools/call", params: callParams("corvo_mistake_status", map[string]any{"mistake_id": "mst_1", "status": "unknown"})},
		{name: "lesson_propose_empty_evidence", method: "tools/call", params: callParams("corvo_lesson_propose", map[string]any{"project_id": "prj_1", "title": "T", "rule": "R", "condition": "C", "evidence": []any{}})},
		{name: "lesson_propose_invalid_scope", method: "tools/call", params: callParams("corvo_lesson_propose", map[string]any{"project_id": "prj_1", "title": "T", "rule": "R", "condition": "C", "evidence": []any{"e"}, "scope": "global"})},
		{name: "claim_zero_ttl", method: "tools/call", params: callParams("corvo_task_claim", map[string]any{"project_id": "prj_1", "lease_ttl_seconds": 0})},
		{name: "claim_too_large_ttl", method: "tools/call", params: callParams("corvo_task_claim", map[string]any{"project_id": "prj_1", "lease_ttl_seconds": 86401})},
		{name: "confirmation_missing_digest", method: "tools/call", params: callParams("corvo_confirmation_request", map[string]any{"action_type": "delete_memory", "target_type": "memory", "target_id": "mem_1", "target_version": "1", "execution_mode": "interactive"})},
		{name: "confirmation_invalid_mode_source", method: "tools/call", params: callParams("corvo_confirmation_request", map[string]any{"action_type": "delete_memory", "action_digest": "sha256:x", "target_type": "memory", "target_id": "mem_1", "target_version": "1", "execution_mode": "interactive", "mode_source": "guessed"})},
		{name: "memory_links_missing_evidence", method: "tools/call", params: callParams("corvo_memory_store", map[string]any{"project_id": "prj_1", "key": "k", "content": "c", "rationale": "r", "links": []any{map[string]any{"to_kind": "memory", "to_ref": "x", "relation": "supports"}}})},
		{name: "memory_links_unknown_field", method: "tools/call", params: callParams("corvo_memory_store", map[string]any{"project_id": "prj_1", "key": "k", "content": "c", "rationale": "r", "links": []any{map[string]any{"to_kind": "memory", "to_ref": "x", "relation": "supports", "evidence": "e", "extra": true}}})},
		{name: "memory_store_both_forced_aliases", method: "tools/call", params: callParams("corvo_memory_store", map[string]any{"project_id": "prj_1", "key": "k", "content": "c", "rationale": "r", "forced": true, "force": true})},
		{name: "initialize_bad_protocol_type", method: "initialize", params: map[string]any{"protocolVersion": 123}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  tc.method,
				"params":  tc.params,
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			responses, _ := runServer(t, s, string(line)+"\n")
			if len(responses) != 1 {
				t.Fatalf("got %d responses, want 1", len(responses))
			}
			if _, hasResult := responses[0]["result"]; hasResult {
				t.Fatalf("validation failure returned a result: %v", responses[0])
			}
			code, message, _ := errorInfo(t, responses[0])
			if code != codeInvalidParams {
				t.Fatalf("code = %d (%s), want %d", code, message, codeInvalidParams)
			}
			if !strings.Contains(message, "Invalid params") {
				t.Fatalf("message = %q, want to mention Invalid params", message)
			}
		})
	}
	if fake.count() != 0 {
		t.Fatalf("invalid calls made %d HTTP requests, want 0", fake.count())
	}
}

func TestOversizedLineReturnsParseErrorAndContinues(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)

	huge := strings.Repeat("x", maxMessageBytes+1024)
	input := huge + "\n" + `{"jsonrpc":"2.0","id":7,"method":"ping"}` + "\n"
	responses, _ := runServer(t, s, input)
	if len(responses) != 2 {
		t.Fatalf("got %d responses, want 2", len(responses))
	}
	code, _, _ := errorInfo(t, responses[0])
	if code != codeParseError {
		t.Fatalf("oversized line code = %d, want %d", code, codeParseError)
	}
	if string(responses[0]["id"]) != "null" {
		t.Fatalf("oversized line id = %s, want null", responses[0]["id"])
	}
	if string(responses[1]["id"]) != "7" {
		t.Fatalf("ping after oversized line id = %s, want 7", responses[1]["id"])
	}
	if result := resultMap(t, responses[1]); len(result) != 0 {
		t.Fatalf("ping result = %#v, want empty", result)
	}
}

func TestOversizedFinalLineWithoutNewline(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)
	huge := strings.Repeat("y", maxMessageBytes+10)
	responses, _ := runServer(t, s, huge)
	if len(responses) != 1 {
		t.Fatalf("got %d responses, want 1", len(responses))
	}
	code, _, _ := errorInfo(t, responses[0])
	if code != codeParseError {
		t.Fatalf("code = %d, want %d", code, codeParseError)
	}
}

func TestServeEOFReturnsNil(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)

	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(""), &out); err != nil {
		t.Fatalf("empty input Serve = %v, want nil", err)
	}
	if out.Len() != 0 {
		t.Fatalf("empty input produced output %q", out.String())
	}

	// Final message without trailing newline is processed, then EOF is clean.
	out.Reset()
	input := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if err := s.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ping at EOF Serve = %v, want nil", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d output lines, want 1: %q", len(lines), out.String())
	}
	var resp map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[0]), &resp); err != nil {
		t.Fatalf("output not JSON: %v", err)
	}
	if string(resp["id"]) != "1" {
		t.Fatalf("id = %s, want 1", resp["id"])
	}
}

func TestServeContextCancellationStops(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)

	reader, writer := io.Pipe()
	defer writer.Close()
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ctx, reader, &out)
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Serve did not stop after context cancellation")
	}
	_ = reader.Close()

	// Already-canceled contexts stop immediately as well.
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if err := s.Serve(ctx2, strings.NewReader(""), &out); !errors.Is(err, context.Canceled) {
		t.Fatalf("Serve with canceled ctx = %v, want context.Canceled", err)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestServePropagatesReadAndWriteErrors(t *testing.T) {
	c, _ := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)

	readErr := errors.New("synthetic read failure")
	if err := s.Serve(context.Background(), failingReader{err: readErr}, &bytes.Buffer{}); !errors.Is(err, readErr) {
		t.Fatalf("Serve read error = %v, want %v", err, readErr)
	}
	writeErr := errors.New("synthetic write failure")
	input := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	if err := s.Serve(context.Background(), strings.NewReader(input), failingWriter{err: writeErr}); !errors.Is(err, writeErr) {
		t.Fatalf("Serve write error = %v, want %v", err, writeErr)
	}
}

func TestServeSequentialCallsAndIsolation(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"call":%d}`, call)
	})
	s := newTestMCPServer(t, c, "test-1.0", "", nil)
	var input strings.Builder
	input.WriteString(toolCallLine(t, "corvo_lessons_active", map[string]any{}))
	line2, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "corvo_lessons_active", "arguments": map[string]any{}},
	})
	input.Write(line2)
	input.WriteString("\n")

	responses, _ := runServer(t, s, input.String())
	if len(responses) != 2 {
		t.Fatalf("got %d responses, want 2", len(responses))
	}
	for i, resp := range responses {
		_, text := extractToolResult(t, resp)
		decoded := decodeRaw(t, []byte(text)).(map[string]any)
		if fmt.Sprint(decoded["call"]) != fmt.Sprint(i+1) {
			t.Fatalf("response %d call = %v, want %d", i, decoded["call"], i+1)
		}
	}
	if fake.count() != 2 {
		t.Fatalf("requests = %d, want 2", fake.count())
	}
}

func TestNewRejectsNilClient(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatalf("New with nil client returned nil error")
	}
}

func TestDefaultProjectIDInjectionPreservesExplicitWorkspaceScope(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[],"citations":[],"confirmations":[]}`)
	})
	s, err := New(Config{Client: c, Version: "test-1.0", DefaultProjectID: "prj_auto"})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	input := toolCallLine(t, "corvo_instructions_effective", map[string]any{"workspace_id": "wsp_1"}) +
		toolCallLine(t, "corvo_lessons_active", map[string]any{"workspace_id": "wsp_1"}) +
		toolCallLine(t, "corvo_confirmation_request", map[string]any{
			"workspace_id": "wsp_1", "action_type": "delete", "action_digest": "sha256:abc",
			"target_type": "memory", "target_id": "mem_1", "target_version": "1", "execution_mode": "interactive",
		})
	responses, _ := runServer(t, s, input)
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}
	reqs := fake.snapshot()
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want 3: %+v", len(reqs), reqs)
	}
	if reqs[0].Path != "/v1/instructions/effective" || reqs[0].Query.Get("workspace_id") != "wsp_1" || reqs[0].Query.Has("project_id") {
		t.Fatalf("instructions effective request = %+v, want workspace-only without injected project", reqs[0])
	}
	if reqs[1].Path != "/v1/lessons/active" || reqs[1].Query.Get("workspace_id") != "wsp_1" || reqs[1].Query.Has("project_id") {
		t.Fatalf("lessons active request = %+v, want workspace-only without injected project", reqs[1])
	}
	var confirmBody map[string]any
	if err := json.Unmarshal(reqs[2].Body, &confirmBody); err != nil {
		t.Fatalf("decode confirmation body: %v", err)
	}
	if confirmBody["workspace_id"] != "wsp_1" || confirmBody["project_id"] != nil {
		t.Fatalf("confirmation body = %#v, want workspace-only without injected project_id", confirmBody)
	}
}

func TestDefaultProjectIDInjectsForOptionalProjectToolsWithoutWorkspace(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[]}`)
	})
	s, err := New(Config{Client: c, Version: "test-1.0", DefaultProjectID: "prj_auto"})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	input := toolCallLine(t, "corvo_instructions_effective", map[string]any{}) +
		toolCallLine(t, "corvo_lessons_active", map[string]any{}) +
		toolCallLine(t, "corvo_lessons_proposed", map[string]any{})
	responses, _ := runServer(t, s, input)
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}
	reqs := fake.snapshot()
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want 3: %+v", len(reqs), reqs)
	}
	for i, req := range reqs {
		if req.Query.Get("project_id") != "prj_auto" {
			t.Fatalf("request %d = %+v, want injected project_id=prj_auto", i, req)
		}
	}
}

func TestDefaultProjectIDTreatsNullAsAbsent(t *testing.T) {
	c, fake := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"instructions":[],"lessons":[],"citations":[]}`)
	})
	s, err := New(Config{Client: c, Version: "test-1.0", DefaultProjectID: "prj_auto"})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	input := toolCallLine(t, "corvo_context", map[string]any{"project_id": nil, "query": "auto"}) +
		toolCallLine(t, "corvo_lessons_active", map[string]any{"workspace_id": "wsp_1", "project_id": nil})
	responses, _ := runServer(t, s, input)
	if len(responses) != 2 {
		t.Fatalf("got %d responses, want 2", len(responses))
	}
	reqs := fake.snapshot()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2: %+v", len(reqs), reqs)
	}
	if reqs[0].Path != "/v1/projects/prj_auto/context-bundle" {
		t.Fatalf("context request = %+v, want default project injected for null", reqs[0])
	}
	if reqs[1].Path != "/v1/lessons/active" || reqs[1].Query.Get("workspace_id") != "wsp_1" || reqs[1].Query.Has("project_id") {
		t.Fatalf("lessons active null request = %+v, want workspace-only and project omitted", reqs[1])
	}
}
