package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	normalTokenSecret = "normal-secret-token"
	bootTokenSecret   = "boot-secret-token"
)

type cliResult struct {
	code   int
	stdout string
	stderr string
}

type recordedRequest struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

func runCLI(t *testing.T, args []string, stdin string, env map[string]string) cliResult {
	t.Helper()
	// Isolate tests from any .corvo/project.json in the repository working tree.
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	getenv := func(key string) string { return env[key] }
	code := Run(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr, getenv)
	return cliResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func newUncalledServer(t *testing.T) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var called atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"unexpected request"}}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &called
}

func assertJSONEqual(t *testing.T, got []byte, want any) {
	t.Helper()
	rawWant, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal want: %v", err)
	}
	var gotVal, wantVal any
	if err := json.Unmarshal(got, &gotVal); err != nil {
		t.Fatalf("decode got JSON: %v; raw=%s", err, got)
	}
	if err := json.Unmarshal(rawWant, &wantVal); err != nil {
		t.Fatalf("decode want JSON: %v", err)
	}
	if !reflect.DeepEqual(gotVal, wantVal) {
		t.Fatalf("JSON mismatch\n got: %s\nwant: %s", got, rawWant)
	}
}

func TestCommandsAcrossDomains(t *testing.T) {
	type commandCase struct {
		name       string
		args       []string
		stdin      string
		env        map[string]string
		wantMethod string
		wantPath   string
		wantQuery  url.Values
		wantBody   any // nil means expect no request body
		wantAuth   string
		wantStdout any
		respStatus int
		respBody   string
	}

	contenders := `[{"source":"memory","scope":"project","author":"alice","consequence":"stale"}]`
	links := `[{"to_kind":"memory","to_ref":"k2","relation":"supports","evidence":"e"}]`
	workflowJSON := `{"name":"wf","definition":{"initial_state":"todo","states":[{"name":"todo"}],"transitions":[]}}`

	cases := []commandCase{
		{
			name: "health", args: []string{"health"},
			env:        map[string]string{"CORVO_TOKEN": ""},
			wantMethod: http.MethodGet, wantPath: "/healthz", wantAuth: "none",
			respBody: `{"status":"ok"}`,
		},
		{
			name: "ready", args: []string{"ready"},
			env:        map[string]string{"CORVO_TOKEN": ""},
			wantMethod: http.MethodGet, wantPath: "/readyz", wantAuth: "none",
			respBody: `{"status":"ready"}`,
		},
		{
			name: "me", args: []string{"me"},
			wantMethod: http.MethodGet, wantPath: "/v1/me",
			respBody: `{"principal":{"id":"prn_1"}}`,
		},
		{
			name:       "bootstrap",
			args:       []string{"bootstrap", "--organization", "Acme", "--owner", "Ivan", "--email", "ivan@example.com"},
			wantMethod: http.MethodPost, wantPath: "/v1/bootstrap", wantAuth: "bootstrap",
			wantBody: map[string]any{
				"organization_name":  "Acme",
				"owner_display_name": "Ivan",
				"owner_email":        "ivan@example.com",
			},
			respStatus: http.StatusCreated,
			respBody:   `{"organization":{"id":"org_1"},"owner":{"id":"prn_1"},"token":{"plain":"issued-token-value","token":{"id":"tok_1"}}}`,
		},
		{
			name:       "workspaces create",
			args:       []string{"workspaces", "create", "--name", "WS"},
			wantMethod: http.MethodPost, wantPath: "/v1/workspaces",
			wantBody:   map[string]any{"name": "WS"},
			respStatus: http.StatusCreated, respBody: `{"id":"wsp_1","name":"WS"}`,
		},
		{
			name:       "workspaces list",
			args:       []string{"workspaces", "list", "--limit", "25"},
			wantMethod: http.MethodGet, wantPath: "/v1/workspaces",
			wantQuery: url.Values{"limit": {"25"}},
			respBody:  `{"workspaces":[{"id":"wsp_1"}]}`,
		},
		{
			name:       "projects create",
			args:       []string{"projects", "create", "--workspace", "wsp_1", "--name", "Proj", "--description", "Desc"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects",
			wantBody:   map[string]any{"workspace_id": "wsp_1", "name": "Proj", "description": "Desc"},
			respStatus: http.StatusCreated, respBody: `{"id":"prj_1","name":"Proj"}`,
		},
		{
			name:       "projects list",
			args:       []string{"projects", "list", "--workspace", "wsp_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects",
			wantQuery: url.Values{"workspace_id": {"wsp_1"}},
			respBody:  `{"projects":[{"id":"prj_1"}]}`,
		},
		{
			name:       "principals create human",
			args:       []string{"principals", "create", "--kind", "human", "--name", "Ana", "--email", "ana@example.com", "--role", "owner"},
			wantMethod: http.MethodPost, wantPath: "/v1/principals",
			wantBody: map[string]any{
				"kind": "human", "display_name": "Ana", "email": "ana@example.com", "role": "owner",
			},
			respStatus: http.StatusCreated, respBody: `{"principal":{"id":"prn_1"}}`,
		},
		{
			name: "principals create agent",
			args: []string{"principals", "create", "--kind", "agent", "--name", "Bot", "--provider", "anthropic",
				"--model", "claude-x", "--execution-mode", "auto", "--reasoning-effort", "high", "--temperature", "0.2"},
			wantMethod: http.MethodPost, wantPath: "/v1/principals",
			wantBody: map[string]any{
				"kind": "agent", "display_name": "Bot",
				"agent_parameters": map[string]any{
					"provider": "anthropic", "model": "claude-x", "execution_mode": "auto",
					"reasoning_effort": "high", "temperature": 0.2,
				},
			},
			respStatus: http.StatusCreated, respBody: `{"principal":{"id":"prn_2"},"agent_profile":{"provider":"anthropic"}}`,
		},
		{
			name:       "principals list",
			args:       []string{"principals", "list", "--limit", "10"},
			wantMethod: http.MethodGet, wantPath: "/v1/principals",
			wantQuery: url.Values{"limit": {"10"}},
			respBody:  `{"principals":[{"id":"prn_1"}],"agent_profiles":[]}`,
		},
		{
			name: "principals create agent full parameters",
			args: []string{"principals", "create", "--kind", "agent", "--name", "Full Bot", "--provider", "anthropic",
				"--model", "claude-x", "--model-version", "2026-01", "--reasoning-mode", "extended",
				"--reasoning-effort", "high", "--temperature", "0.2", "--top-p", "0.9",
				"--harness", "opencode", "--harness-version", "1.2.3", "--client-version", "4.5.6",
				"--prompt-template-id", "tpl_1", "--session-id", "sess_1", "--run-id", "run_1",
				"--execution-mode", "auto", "--metadata", `{"team":"platform","ticket":"7"}`},
			wantMethod: http.MethodPost, wantPath: "/v1/principals",
			wantBody: map[string]any{
				"kind": "agent", "display_name": "Full Bot",
				"agent_parameters": map[string]any{
					"provider": "anthropic", "model": "claude-x", "model_version": "2026-01",
					"reasoning_mode": "extended", "reasoning_effort": "high",
					"temperature": 0.2, "top_p": 0.9, "harness": "opencode",
					"harness_version": "1.2.3", "client_version": "4.5.6",
					"prompt_template_id": "tpl_1", "session_id": "sess_1", "run_id": "run_1",
					"execution_mode": "auto",
					"metadata":       map[string]any{"team": "platform", "ticket": "7"},
				},
			},
			respStatus: http.StatusCreated, respBody: `{"principal":{"id":"prn_3"},"agent_profile":{"provider":"anthropic"}}`,
		},
		{
			name:       "tokens issue",
			args:       []string{"tokens", "issue", "--principal", "prn_1", "--label", "cli", "--expires-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/principals/prn_1/tokens",
			wantBody:   map[string]any{"label": "cli", "expires_at": "2030-01-02T03:04:05Z"},
			respStatus: http.StatusCreated, respBody: `{"plain":"issued-token-value","token":{"id":"tok_1"}}`,
		},
		{
			name:       "tokens revoke",
			args:       []string{"tokens", "revoke", "--token-id", "tok_1"},
			wantMethod: http.MethodDelete, wantPath: "/v1/tokens/tok_1",
			respStatus: http.StatusNoContent,
			wantStdout: map[string]any{"revoked": true, "token_id": "tok_1"},
		},
		{
			name:       "tokens list",
			args:       []string{"tokens", "list"},
			wantMethod: http.MethodGet, wantPath: "/v1/tokens",
			respBody: `{"tokens":[{"id":"tok_1"}]}`,
		},
		{
			name: "memories put",
			args: []string{"memories", "put", "--project", "prj_1", "--key", "arch", "--content", "hello",
				"--rationale", "why", "--digest", "sha256:x", "--expected-parent-hash", "abcdef", "--force",
				"--links", links},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/memories",
			wantBody: map[string]any{
				"key": "arch", "content": "hello", "rationale": "why", "digest": "sha256:x",
				"expected_parent_hash": "abcdef", "forced": true,
				"links": []any{map[string]any{"to_kind": "memory", "to_ref": "k2", "relation": "supports", "evidence": "e"}},
			},
			respStatus: http.StatusCreated, respBody: `{"memory":{"key":"arch"},"created":true}`,
		},
		{
			name:       "memories put stdin",
			args:       []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content-file", "-", "--rationale", "r"},
			stdin:      "content from stdin",
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/memories",
			wantBody:   map[string]any{"key": "k", "content": "content from stdin", "rationale": "r"},
			respStatus: http.StatusCreated, respBody: `{"created":true}`,
		},
		{
			name:       "memories get",
			args:       []string{"memories", "get", "--project", "prj_1", "--key", "k1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/memories/by-key",
			wantQuery: url.Values{"key": {"k1"}},
			respBody:  `{"key":"k1","content":"v"}`,
		},
		{
			name:       "memories list",
			args:       []string{"memories", "list", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/memories",
			respBody: `{"memories":[{"key":"k1"}]}`,
		},
		{
			name:       "memories history",
			args:       []string{"memories", "history", "--project", "prj_1", "--key", "k1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/memories/history",
			wantQuery: url.Values{"key": {"k1"}},
			respBody:  `{"revisions":[{"seq":1}]}`,
		},
		{
			name:       "memories archive",
			args:       []string{"memories", "archive", "--project", "prj_1", "--key", "k1", "--reason", "old"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/memories/archive",
			wantBody: map[string]any{"key": "k1", "reason": "old"},
			respBody: `{"key":"k1","archived":true}`,
		},
		{
			name:       "memories restore",
			args:       []string{"memories", "restore", "--project", "prj_1", "--key", "k1"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/memories/restore",
			wantBody: map[string]any{"key": "k1"},
			respBody: `{"key":"k1","archived":false}`,
		},
		{
			name:       "memories index",
			args:       []string{"memories", "index", "--project", "prj_1", "--key", "k1"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/memories/index",
			wantBody: map[string]any{"key": "k1"},
			respBody: `{"memory_key":"k1","chunks":[]}`,
		},
		{
			name: "graph link",
			args: []string{"graph", "link", "--project", "prj_1", "--from-kind", "memory", "--from-ref", "k1",
				"--to-kind", "task", "--to-ref", "tsk_1", "--relation", "supports", "--evidence", "ev", "--source", "cli"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/graph/edges",
			wantBody: map[string]any{
				"from":     map[string]any{"kind": "memory", "ref": "k1"},
				"to":       map[string]any{"kind": "task", "ref": "tsk_1"},
				"relation": "supports", "evidence": "ev", "source": "cli",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"edg_1"}`,
		},
		{
			name: "graph traverse",
			args: []string{"graph", "traverse", "--project", "prj_1", "--kind", "memory", "--ref", "k1",
				"--depth", "2", "--direction", "out", "--relations", "supports,contradicts"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/graph/traverse",
			wantQuery: url.Values{
				"kind": {"memory"}, "ref": {"k1"}, "depth": {"2"},
				"direction": {"out"}, "relations": {"supports,contradicts"},
			},
			respBody: `{"nodes":[],"edges":[]}`,
		},
		{
			name:       "graph traverse default direction",
			args:       []string{"graph", "traverse", "--project", "prj_1", "--kind", "memory", "--ref", "k1", "--depth", "1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/graph/traverse",
			wantQuery: url.Values{"kind": {"memory"}, "ref": {"k1"}, "depth": {"1"}, "direction": {"both"}},
			respBody:  `{"nodes":[],"edges":[]}`,
		},
		{
			name:       "graph unlink",
			args:       []string{"graph", "unlink", "--project", "prj_1", "--edge-id", "edg_1"},
			wantMethod: http.MethodDelete, wantPath: "/v1/projects/prj_1/graph/edges/edg_1",
			respStatus: http.StatusNoContent,
			wantStdout: map[string]any{"unlinked": true, "project_id": "prj_1", "edge_id": "edg_1"},
		},
		{
			name:       "search",
			args:       []string{"search", "--project", "prj_1", "--query", "foo", "--limit", "5", "--mode", "lexical"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/search",
			wantBody: map[string]any{"query": "foo", "limit": 5, "mode": "lexical"},
			respBody: `{"hits":[],"mode":"lexical"}`,
		},
		{
			name: "context",
			args: []string{"context", "--project", "prj_1", "--query", "foo", "--budget-tokens", "1000",
				"--max-snippets", "3", "--limit", "4", "--mode", "hybrid"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/context",
			wantBody: map[string]any{
				"query": "foo", "budget_tokens": 1000, "max_snippets": 3, "limit": 4, "mode": "hybrid",
			},
			respBody: `{"citations":[],"budget_tokens":1000}`,
		},
		{
			name:       "workflow set stdin",
			args:       []string{"workflow", "set", "--project", "prj_1", "--file", "-"},
			stdin:      workflowJSON,
			wantMethod: http.MethodPut, wantPath: "/v1/projects/prj_1/workflow",
			wantBody: map[string]any{
				"name": "wf",
				"definition": map[string]any{
					"initial_state": "todo",
					"states":        []any{map[string]any{"name": "todo"}},
					"transitions":   []any{},
				},
			},
			respBody: `{"id":"wfl_1","version":1}`,
		},
		{
			name:       "workflow get",
			args:       []string{"workflow", "get", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/workflow",
			respBody: `{"id":"wfl_1","name":"wf"}`,
		},
		{
			name: "tasks create",
			args: []string{"tasks", "create", "--project", "prj_1", "--title", "Do", "--description", "desc",
				"--priority", "3", "--parent", "tsk_0", "--assignee", "prn_1", "--due-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/tasks",
			wantBody: map[string]any{
				"title": "Do", "description": "desc", "priority": 3,
				"parent_task_id": "tsk_0", "assignee_principal_id": "prn_1",
				"due_at": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"tsk_1"}`,
		},
		{
			name:       "tasks list",
			args:       []string{"tasks", "list", "--project", "prj_1", "--status", "open", "--assignee", "prn_1", "--parent", "tsk_0"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/tasks",
			wantQuery: url.Values{"status": {"open"}, "assignee_principal_id": {"prn_1"}, "parent_task_id": {"tsk_0"}},
			respBody:  `{"tasks":[{"id":"tsk_1"}]}`,
		},
		{
			name:       "tasks get",
			args:       []string{"tasks", "get", "--project", "prj_1", "--task", "tsk_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/tasks/tsk_1",
			respBody: `{"id":"tsk_1"}`,
		},
		{
			name:       "tasks claim",
			args:       []string{"tasks", "claim", "--project", "prj_1", "--task", "tsk_1", "--lease-ttl-seconds", "60"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/tasks/claim",
			wantBody: map[string]any{"task_id": "tsk_1", "lease_ttl_seconds": 60},
			respBody: `{"id":"tsk_1","lease_id":"les_1"}`,
		},
		{
			name:       "tasks renew",
			args:       []string{"tasks", "renew", "--project", "prj_1", "--task", "tsk_1", "--lease", "les_1", "--ttl-seconds", "120"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/tasks/tsk_1/lease/renew",
			wantBody: map[string]any{"lease_id": "les_1", "ttl_seconds": 120},
			respBody: `{"id":"tsk_1","lease_id":"les_1"}`,
		},
		{
			name: "tasks transition",
			args: []string{"tasks", "transition", "--project", "prj_1", "--task", "tsk_1", "--to", "done",
				"--lease", "les_1", "--rationale", "finished"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/tasks/tsk_1/transition",
			wantBody: map[string]any{"to_status": "done", "lease_id": "les_1", "rationale": "finished"},
			respBody: `{"id":"tsk_1","status":"done"}`,
		},
		{
			name: "tasks handoff",
			args: []string{"tasks", "handoff", "--project", "prj_1", "--task", "tsk_1", "--lease", "les_1",
				"--outcome", "done", "--summary", "all good", "--evidence", "e1", "--evidence", "e2",
				"--complete", "--to-status", "done"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/tasks/tsk_1/handoffs",
			wantBody: map[string]any{
				"lease_id": "les_1", "outcome": "done", "summary": "all good",
				"evidence": []any{"e1", "e2"}, "complete": true, "to_status": "done",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"hof_1"}`,
		},
		{
			name: "time add",
			args: []string{"time", "add", "--project", "prj_1", "--duration-seconds", "300", "--task", "tsk_1",
				"--notes", "worked", "--started-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/time-entries",
			wantBody: map[string]any{
				"duration_seconds": 300, "task_id": "tsk_1",
				"notes": "worked", "started_at": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"tim_1"}`,
		},
		{
			name:       "time start",
			args:       []string{"time", "start", "--project", "prj_1", "--task", "tsk_1", "--notes", "go"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/timers/start",
			wantBody:   map[string]any{"task_id": "tsk_1", "notes": "go"},
			respStatus: http.StatusCreated, respBody: `{"id":"tim_1"}`,
		},
		{
			name:       "time stop",
			args:       []string{"time", "stop", "--project", "prj_1", "--entry", "tim_1"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/timers/tim_1/stop",
			respBody: `{"id":"tim_1","duration_seconds":10}`,
		},
		{
			name:       "stats",
			args:       []string{"stats", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/stats",
			respBody: `{"project_id":"prj_1","tasks_total":0}`,
		},
		{
			name: "instructions create",
			args: []string{"instructions", "create", "--scope", "project", "--workspace", "wsp_1", "--project", "prj_1",
				"--title", "T", "--body", "B", "--priority", "high", "--expires-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/instructions",
			wantBody: map[string]any{
				"scope": "project", "workspace_id": "wsp_1", "project_id": "prj_1",
				"title": "T", "body": "B", "priority": "high", "expires_at": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"ins_1"}`,
		},
		{
			name: "instructions update",
			args: []string{"instructions", "update", "--id", "ins_1", "--expected-version", "2", "--title", "T2",
				"--body", "B2", "--priority", "normal", "--status", "archived"},
			wantMethod: http.MethodPut, wantPath: "/v1/instructions/ins_1",
			wantBody: map[string]any{
				"expected_version": 2, "title": "T2", "body": "B2", "priority": "normal", "status": "archived",
			},
			respBody: `{"id":"ins_1","version":3}`,
		},
		{
			name:       "instructions effective",
			args:       []string{"instructions", "effective", "--workspace", "wsp_1", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/instructions/effective",
			wantQuery: url.Values{"workspace_id": {"wsp_1"}, "project_id": {"prj_1"}},
			respBody:  `{"instructions":[{"precedence_rank":1}]}`,
		},
		{
			name:       "instructions ack",
			args:       []string{"instructions", "ack", "--id", "ins_1"},
			wantMethod: http.MethodPost, wantPath: "/v1/instructions/ins_1/ack",
			respStatus: http.StatusCreated, respBody: `{"id":"ins_ack_1"}`,
		},
		{
			name: "conflicts open",
			args: []string{"conflicts", "open", "--kind", "memory", "--scope", "project",
				"--workspace", "wsp_1", "--project", "prj_1", "--contenders", contenders,
				"--requester-id", "prn_1", "--requester-kind", "agent", "--automated",
				"--policy-floor", "safety", "--deadline", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/conflicts",
			wantBody: map[string]any{
				"kind": "memory", "scope": "project", "workspace_id": "wsp_1", "project_id": "prj_1",
				"contenders": []any{map[string]any{
					"source": "memory", "scope": "project", "author": "alice", "consequence": "stale",
				}},
				"requester_principal_id": "prn_1", "requester_kind": "agent", "automated": true,
				"policy_floor_applied": "safety", "deadline": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"cnf_1"}`,
		},
		{
			name:       "conflicts resolve",
			args:       []string{"conflicts", "resolve", "--id", "cnf_1", "--state", "resolved_by_user", "--reason", "done"},
			wantMethod: http.MethodPost, wantPath: "/v1/conflicts/cnf_1/resolve",
			wantBody: map[string]any{"state": "resolved_by_user", "reason": "done"},
			respBody: `{"id":"cnf_1","state":"resolved_by_user"}`,
		},
		{
			name:       "conflicts list",
			args:       []string{"conflicts", "list", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/conflicts",
			wantQuery: url.Values{"project_id": {"prj_1"}},
			respBody:  `{"conflicts":[{"id":"cnf_1"}]}`,
		},
		{
			name: "confirmations request",
			args: []string{"confirmations", "request", "--action-type", "delete", "--action-digest", "sha256:abc",
				"--target-type", "memory", "--target-id", "mem_1", "--target-version", "2", "--execution-mode", "interactive",
				"--mode-source", "declared", "--workspace", "wsp_1", "--project", "prj_1", "--expires-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/confirmations",
			wantBody: map[string]any{
				"action_type": "delete", "action_digest": "sha256:abc", "target_type": "memory",
				"target_id": "mem_1", "target_version": "2", "execution_mode": "interactive",
				"mode_source": "declared", "workspace_id": "wsp_1", "project_id": "prj_1",
				"expires_at": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"cfm_1"}`,
		},
		{
			name:       "confirmations decide false",
			args:       []string{"confirmations", "decide", "--id", "cfm_1", "--approve=false", "--reason", "no"},
			wantMethod: http.MethodPost, wantPath: "/v1/confirmations/cfm_1/decision",
			wantBody: map[string]any{"approve": false, "reason": "no"},
			respBody: `{"id":"cfm_1","state":"denied"}`,
		},
		{
			name:       "confirmations decide true",
			args:       []string{"confirmations", "decide", "--id", "cfm_1", "--approve", "--reason", "yes"},
			wantMethod: http.MethodPost, wantPath: "/v1/confirmations/cfm_1/decision",
			wantBody: map[string]any{"approve": true, "reason": "yes"},
			respBody: `{"id":"cfm_1","state":"approved"}`,
		},
		{
			name:       "confirmations review",
			args:       []string{"confirmations", "review", "--id", "cfm_1", "--notes", "looks fine"},
			wantMethod: http.MethodPost, wantPath: "/v1/confirmations/cfm_1/review",
			wantBody: map[string]any{"notes": "looks fine"},
			respBody: `{"id":"cfm_1","review_state":"reviewed"}`,
		},
		{
			name:       "confirmations queue",
			args:       []string{"confirmations", "queue", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/confirmations/review-queue",
			wantQuery: url.Values{"project_id": {"prj_1"}},
			respBody:  `{"confirmations":[{"id":"cfm_1"}]}`,
		},
		{
			name: "captures record",
			args: []string{"captures", "record", "--project", "prj_1", "--source", "cli", "--kind", "note",
				"--summary", "sum", "--content-file", "-", "--metadata", `{"k":"v"}`},
			stdin:      "capture content",
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/captures",
			wantBody: map[string]any{
				"source": "cli", "kind": "note", "summary": "sum",
				"content": "capture content", "metadata": map[string]any{"k": "v"},
			},
			respStatus: http.StatusCreated, respBody: `{"event":{"id":"cap_1"},"deduplicated":false}`,
		},
		{
			name:       "captures list",
			args:       []string{"captures", "list", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/projects/prj_1/captures",
			respBody: `{"events":[{"id":"cap_1"}]}`,
		},
		{
			name: "feedback record",
			args: []string{"feedback", "record", "--project", "prj_1", "--target-type", "memory",
				"--target-id", "mem_1", "--outcome", "accepted", "--note", "good"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/feedback",
			wantBody: map[string]any{
				"target_type": "memory", "target_id": "mem_1", "outcome": "accepted", "note": "good",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"fbk_1"}`,
		},
		{
			name: "mistakes record",
			args: []string{"mistakes", "record", "--project", "prj_1", "--root-cause", "rc", "--correction", "fix",
				"--recurrence-trigger", "rt", "--verification", "v", "--task", "tsk_1", "--run", "run_1", "--scope", "project"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/mistakes",
			wantBody: map[string]any{
				"root_cause": "rc", "correction": "fix", "recurrence_trigger": "rt",
				"verification": "v", "task_id": "tsk_1", "run_id": "run_1", "scope": "project",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"mst_1"}`,
		},
		{
			name:       "mistakes status",
			args:       []string{"mistakes", "status", "--id", "mst_1", "--status", "resolved"},
			wantMethod: http.MethodPatch, wantPath: "/v1/mistakes/mst_1/status",
			wantBody: map[string]any{"status": "resolved"},
			respBody: `{"id":"mst_1","status":"resolved"}`,
		},
		{
			name: "lessons propose",
			args: []string{"lessons", "propose", "--project", "prj_1", "--title", "T", "--rule", "R",
				"--condition", "C", "--evidence", "e1", "--evidence", "e2", "--scope", "project",
				"--expires-at", "2030-01-02T03:04:05Z"},
			wantMethod: http.MethodPost, wantPath: "/v1/projects/prj_1/lessons",
			wantBody: map[string]any{
				"title": "T", "rule": "R", "condition": "C", "evidence": []any{"e1", "e2"},
				"scope": "project", "expires_at": "2030-01-02T03:04:05Z",
			},
			respStatus: http.StatusCreated, respBody: `{"id":"les_1"}`,
		},
		{
			name:       "lessons review",
			args:       []string{"lessons", "review", "--id", "les_1", "--decision", "approve", "--note", "ok"},
			wantMethod: http.MethodPost, wantPath: "/v1/lessons/les_1/review",
			wantBody: map[string]any{"decision": "approve", "note": "ok"},
			respBody: `{"id":"les_1","status":"active"}`,
		},
		{
			name:       "lessons active",
			args:       []string{"lessons", "active", "--workspace", "wsp_1", "--project", "prj_1"},
			wantMethod: http.MethodGet, wantPath: "/v1/lessons/active",
			wantQuery: url.Values{"workspace_id": {"wsp_1"}, "project_id": {"prj_1"}},
			respBody:  `{"lessons":[{"id":"les_1"}]}`,
		},
		{
			name:       "lessons proposed",
			args:       []string{"lessons", "proposed", "--project", "prj_1", "--limit", "15"},
			wantMethod: http.MethodGet, wantPath: "/v1/lessons/proposed",
			wantQuery: url.Values{"project_id": {"prj_1"}, "limit": {"15"}},
			respBody:  `{"lessons":[{"id":"les_1"}]}`,
		},
		{
			name:       "lessons retire",
			args:       []string{"lessons", "retire", "--id", "les_1", "--note", "obsolete"},
			wantMethod: http.MethodPost, wantPath: "/v1/lessons/les_1/retire",
			wantBody: map[string]any{"note": "obsolete"},
			respBody: `{"id":"les_1","status":"retired"}`,
		},
	}

	cases = append(cases, commandCase{
		name:       "confirmations pending",
		args:       []string{"confirmations", "pending", "--project", "prj_1", "--limit", "20"},
		wantMethod: http.MethodGet, wantPath: "/v1/confirmations/pending",
		wantQuery: url.Values{"project_id": {"prj_1"}, "limit": {"20"}},
		respBody:  `{"confirmations":[{"id":"cfm_1"}]}`,
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqCh := make(chan recordedRequest, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				reqCh <- recordedRequest{
					Method:   r.Method,
					Path:     r.URL.Path,
					RawQuery: r.URL.RawQuery,
					Header:   r.Header.Clone(),
					Body:     body,
				}
				status := tc.respStatus
				if status == 0 {
					status = http.StatusOK
				}
				if tc.respBody != "" {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(status)
				if tc.respBody != "" {
					_, _ = io.WriteString(w, tc.respBody)
				}
			}))
			defer srv.Close()

			env := map[string]string{
				"CORVO_URL":             srv.URL,
				"CORVO_TOKEN":           normalTokenSecret,
				"CORVO_BOOTSTRAP_TOKEN": bootTokenSecret,
			}
			for k, v := range tc.env {
				env[k] = v
			}
			res := runCLI(t, tc.args, tc.stdin, env)
			if res.code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", res.code, res.stderr)
			}
			if res.stderr != "" {
				t.Fatalf("stderr = %q, want empty", res.stderr)
			}
			if strings.Contains(res.stdout+res.stderr, normalTokenSecret) || strings.Contains(res.stdout+res.stderr, bootTokenSecret) {
				t.Fatalf("configured token leaked into output: stdout=%q stderr=%q", res.stdout, res.stderr)
			}
			var decoded any
			if err := json.Unmarshal([]byte(res.stdout), &decoded); err != nil {
				t.Fatalf("stdout is not valid JSON: %v; stdout=%q", err, res.stdout)
			}
			if tc.wantStdout != nil {
				assertJSONEqual(t, []byte(res.stdout), tc.wantStdout)
			}

			var req recordedRequest
			select {
			case req = <-reqCh:
			default:
				t.Fatalf("server received no request")
			}
			if req.Method != tc.wantMethod {
				t.Fatalf("method = %s, want %s", req.Method, tc.wantMethod)
			}
			if req.Path != tc.wantPath {
				t.Fatalf("path = %s, want %s", req.Path, tc.wantPath)
			}
			if req.RawQuery != tc.wantQuery.Encode() {
				t.Fatalf("query = %q, want %q", req.RawQuery, tc.wantQuery.Encode())
			}
			wantAuth := "Bearer " + normalTokenSecret
			switch tc.wantAuth {
			case "none":
				wantAuth = ""
			case "bootstrap":
				wantAuth = "Bearer " + bootTokenSecret
			}
			authValues := req.Header.Values("Authorization")
			if wantAuth == "" {
				if len(authValues) != 0 {
					t.Fatalf("Authorization = %v, want absent", authValues)
				}
			} else if len(authValues) != 1 || authValues[0] != wantAuth {
				t.Fatalf("Authorization = %v, want [%s]", authValues, wantAuth)
			}
			if tc.wantBody == nil {
				if len(bytes.TrimSpace(req.Body)) != 0 {
					t.Fatalf("request body = %q, want empty", req.Body)
				}
			} else {
				if ct := req.Header.Get("Content-Type"); ct != "application/json" {
					t.Fatalf("Content-Type = %q, want application/json", ct)
				}
				assertJSONEqual(t, req.Body, tc.wantBody)
			}
		})
	}
}

func TestHelpExit0(t *testing.T) {
	srv, called := newUncalledServer(t)
	cases := [][]string{
		{"--help"},
		{"-h"},
		{"help"},
		{"memories", "--help"},
		{"memories", "-h"},
		{"memories", "help"},
		{"health", "--help"},
		{"audit", "--help"},
		{"memories", "put", "-h"},
		{"workspaces", "list", "--help"},
		{"principals", "list", "--help"},
		{"tokens", "list", "--help"},
		{"confirmations", "pending", "--help"},
		{"lessons", "proposed", "--help"},
	}
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	for _, args := range cases {
		res := runCLI(t, args, "", env)
		if res.code != ExitOK {
			t.Fatalf("args %v exit code = %d, want %d; stderr=%q", args, res.code, ExitOK, res.stderr)
		}
		if res.stderr != "" {
			t.Fatalf("args %v produced stderr %q, want empty", args, res.stderr)
		}
		if !strings.Contains(res.stdout, "Usage:") {
			t.Fatalf("args %v stdout = %q, want usage text", args, res.stdout)
		}
		if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
			t.Fatalf("args %v leaked configured token", args)
		}
	}
	if called.Load() {
		t.Fatalf("help requests must not contact the API")
	}
}

func TestUsageErrorsExit2(t *testing.T) {
	srv, called := newUncalledServer(t)
	cases := [][]string{
		nil,
		{"bogus"},
		{"memories"},
		{"memories", "bogus"},
		{"health", "--bogus"},
		{"projects", "create", "--workspace", "wsp_1"},
		{"memories", "put", "--project", "prj_1", "--key", "k", "--rationale", "r"},
		{"confirmations", "decide", "--id", "cfm_1", "--reason", "r"},
		{"tasks", "create", "--project", "prj_1", "--title", "t", "extra"},
		{"lessons", "propose", "--project", "prj_1", "--title", "T", "--rule", "R", "--condition", "C"},
		{"workspaces", "list", "--limit", "0"},
		{"principals", "list", "--limit", "201"},
		{"confirmations", "pending", "--limit", "abc"},
		{"principals", "create", "--kind", "human", "--name", "H", "--provider", "p"},
		{"principals", "create", "--kind", "agent", "--name", "A", "--provider", "p", "--model", "m", "--temperature", "3"},
		{"principals", "create", "--kind", "agent", "--name", "A", "--provider", "p", "--model", "m", "--top-p", "0"},
		{"principals", "create", "--kind", "agent", "--name", "A", "--provider", "p", "--model", "m", "--metadata", `{"k":1}`},
		{"principals", "create", "--kind", "agent", "--name", "A", "--provider", "p", "--model", "m", "--metadata", `not-json`},
	}
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	for _, args := range cases {
		res := runCLI(t, args, "", env)
		if res.code != ExitUsage {
			t.Fatalf("args %v exit code = %d, want %d; stderr=%q", args, res.code, ExitUsage, res.stderr)
		}
		if res.stderr == "" {
			t.Fatalf("args %v produced empty stderr", args)
		}
		if res.stdout != "" {
			t.Fatalf("args %v produced stdout %q, want empty", args, res.stdout)
		}
		if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
			t.Fatalf("args %v leaked configured token", args)
		}
	}
	if called.Load() {
		t.Fatalf("usage errors must not contact the API")
	}
}

func TestMissingTokensAndConfigErrorsExit2(t *testing.T) {
	srv, called := newUncalledServer(t)

	t.Run("missing CORVO_TOKEN", func(t *testing.T) {
		res := runCLI(t, []string{"me"}, "", map[string]string{"CORVO_URL": srv.URL})
		if res.code != ExitUsage {
			t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitUsage, res.stderr)
		}
		if !strings.Contains(res.stderr, "CORVO_TOKEN") {
			t.Fatalf("stderr = %q, want mention of CORVO_TOKEN", res.stderr)
		}
	})
	t.Run("blank CORVO_TOKEN", func(t *testing.T) {
		res := runCLI(t, []string{"me"}, "", map[string]string{"CORVO_URL": srv.URL, "CORVO_TOKEN": "   "})
		if res.code != ExitUsage || !strings.Contains(res.stderr, "CORVO_TOKEN") {
			t.Fatalf("code=%d stderr=%q, want usage and CORVO_TOKEN", res.code, res.stderr)
		}
	})
	t.Run("bootstrap missing bootstrap token", func(t *testing.T) {
		res := runCLI(t, []string{"bootstrap", "--organization", "O", "--owner", "D", "--email", "e@x"},
			"", map[string]string{"CORVO_URL": srv.URL, "CORVO_TOKEN": normalTokenSecret})
		if res.code != ExitUsage {
			t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitUsage, res.stderr)
		}
		if !strings.Contains(res.stderr, "CORVO_BOOTSTRAP_TOKEN") {
			t.Fatalf("stderr = %q, want mention of CORVO_BOOTSTRAP_TOKEN", res.stderr)
		}
		if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
			t.Fatalf("leaked token in output")
		}
	})
	t.Run("invalid URL", func(t *testing.T) {
		res := runCLI(t, []string{"me"}, "", map[string]string{
			"CORVO_URL":   "ftp://example.com",
			"CORVO_TOKEN": normalTokenSecret,
		})
		if res.code != ExitUsage {
			t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitUsage, res.stderr)
		}
		if !strings.Contains(res.stderr, "CORVO_URL") && !strings.Contains(res.stderr, "base URL") {
			t.Fatalf("stderr = %q, want CORVO_URL validation error", res.stderr)
		}
		if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
			t.Fatalf("leaked token in output")
		}
	})
	if called.Load() {
		t.Fatalf("configuration errors must not contact the API")
	}
}

func TestAPIErrorExit1(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"project not found","details":{},"retryable":false,"request_id":"req_err_123"}}`)
	}))
	defer srv.Close()
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	res := runCLI(t, []string{"memories", "list", "--project", "prj_1"}, "", env)
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitRuntime, res.stderr)
	}
	if res.stdout != "" {
		t.Fatalf("stdout = %q, want empty", res.stdout)
	}
	for _, want := range []string{"not_found", "project not found", "req_err_123", "404"} {
		if !strings.Contains(res.stderr, want) {
			t.Fatalf("stderr = %q, want substring %q", res.stderr, want)
		}
	}
	if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
		t.Fatalf("configured token leaked into error output")
	}
}

func TestRawErrorBodyDoesNotLeakToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "rejected Authorization: Bearer "+normalTokenSecret)
	}))
	defer srv.Close()
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	res := runCLI(t, []string{"me"}, "", env)
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitRuntime, res.stderr)
	}
	if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
		t.Fatalf("configured token leaked: stdout=%q stderr=%q", res.stdout, res.stderr)
	}
	if strings.Contains(res.stderr, "rejected Authorization") {
		t.Fatalf("raw error body leaked: %q", res.stderr)
	}
}

func TestParsingFailuresExit2WithoutRequest(t *testing.T) {
	srv, called := newUncalledServer(t)
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	cases := []struct {
		name  string
		args  []string
		stdin string
	}{
		{"links invalid JSON", []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content", "c", "--rationale", "r", "--links", "{bad"}, ""},
		{"links not array", []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content", "c", "--rationale", "r", "--links", `{"a":1}`}, ""},
		{"content and content-file", []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content", "c", "--content-file", "-", "--rationale", "r"}, "x"},
		{"neither content nor file", []string{"memories", "put", "--project", "prj_1", "--key", "k", "--rationale", "r"}, ""},
		{"contenders invalid JSON", []string{"conflicts", "open", "--kind", "k", "--scope", "s", "--contenders", "not-json"}, ""},
		{"metadata not object", []string{"captures", "record", "--project", "prj_1", "--source", "s", "--kind", "k", "--summary", "sum", "--content", "c", "--metadata", "[]"}, ""},
		{"workflow invalid JSON", []string{"workflow", "set", "--project", "prj_1", "--file", "-"}, "{bad"},
		{"agent missing model", []string{"principals", "create", "--kind", "agent", "--name", "B", "--provider", "p"}, ""},
		{"agent missing provider", []string{"principals", "create", "--kind", "agent", "--name", "B", "--model", "m"}, ""},
		{"human with agent flag", []string{"principals", "create", "--kind", "human", "--name", "H", "--provider", "p"}, ""},
		{"invalid principal kind", []string{"principals", "create", "--kind", "robot", "--name", "R"}, ""},
		{"invalid temperature", []string{"principals", "create", "--kind", "agent", "--name", "B", "--provider", "p", "--model", "m", "--temperature", "abc"}, ""},
		{"invalid expires-at", []string{"tokens", "issue", "--principal", "prn_1", "--label", "l", "--expires-at", "tomorrow"}, ""},
		{"invalid search mode", []string{"search", "--project", "prj_1", "--query", "q", "--mode", "bogus"}, ""},
		{"negative budget", []string{"context", "--project", "prj_1", "--query", "q", "--budget-tokens", "-1"}, ""},
		{"depth out of range", []string{"graph", "traverse", "--project", "prj_1", "--kind", "k", "--ref", "r", "--depth", "9"}, ""},
		{"invalid direction", []string{"graph", "traverse", "--project", "prj_1", "--kind", "k", "--ref", "r", "--depth", "2", "--direction", "sideways"}, ""},
		{"missing depth", []string{"graph", "traverse", "--project", "prj_1", "--kind", "k", "--ref", "r"}, ""},
		{"invalid instruction scope", []string{"instructions", "create", "--scope", "galaxy", "--title", "t", "--body", "b"}, ""},
		{"invalid instruction status", []string{"instructions", "update", "--id", "ins_1", "--expected-version", "1", "--title", "t", "--body", "b", "--priority", "high", "--status", "deleted"}, ""},
		{"negative expected-version", []string{"instructions", "update", "--id", "ins_1", "--expected-version", "0", "--title", "t", "--body", "b", "--priority", "high"}, ""},
		{"invalid feedback outcome", []string{"feedback", "record", "--project", "prj_1", "--target-type", "t", "--target-id", "id", "--outcome", "maybe", "--note", "n"}, ""},
		{"invalid lesson decision", []string{"lessons", "review", "--id", "les_1", "--decision", "maybe", "--note", "n"}, ""},
		{"zero duration", []string{"time", "add", "--project", "prj_1", "--duration-seconds", "0"}, ""},
		{"missing target-version", []string{"confirmations", "request", "--action-type", "a", "--action-digest", "d", "--target-type", "t", "--target-id", "id", "--execution-mode", "auto"}, ""},
		{"missing lease ttl", []string{"tasks", "claim", "--project", "prj_1"}, ""},
		{"negative renew ttl", []string{"tasks", "renew", "--project", "prj_1", "--task", "t", "--lease", "l", "--ttl-seconds", "-5"}, ""},
		{"missing workflow file", []string{"workflow", "set", "--project", "prj_1"}, ""},
		{"invalid due-at", []string{"tasks", "create", "--project", "prj_1", "--title", "t", "--due-at", "today"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runCLI(t, tc.args, tc.stdin, env)
			if res.code != ExitUsage {
				t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitUsage, res.stderr)
			}
			if res.stderr == "" {
				t.Fatalf("expected usage error on stderr")
			}
			if res.stdout != "" {
				t.Fatalf("stdout = %q, want empty", res.stdout)
			}
			if strings.Contains(res.stdout+res.stderr, normalTokenSecret) {
				t.Fatalf("leaked configured token")
			}
		})
	}
	if called.Load() {
		t.Fatalf("parsing failures must not contact the API")
	}
}

func TestMemoriesPutContentFileFromPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "content.md")
	if err := os.WriteFile(path, []byte("file content body"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	reqCh := make(chan recordedRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reqCh <- recordedRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"created":true}`)
	}))
	defer srv.Close()
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	res := runCLI(t, []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content-file", path, "--rationale", "r"}, "", env)
	if res.code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", res.code, res.stderr)
	}
	req := <-reqCh
	assertJSONEqual(t, req.Body, map[string]any{"key": "k", "content": "file content body", "rationale": "r"})
}

func TestContentFileReadErrorExit1(t *testing.T) {
	srv, called := newUncalledServer(t)
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": normalTokenSecret,
	}
	res := runCLI(t, []string{"memories", "put", "--project", "prj_1", "--key", "k", "--content-file", filepath.Join(t.TempDir(), "missing.txt"), "--rationale", "r"}, "", env)
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stderr=%q", res.code, ExitRuntime, res.stderr)
	}
	if res.stderr == "" {
		t.Fatalf("expected error on stderr")
	}
	if called.Load() {
		t.Fatalf("missing content file must not contact the API")
	}
}
