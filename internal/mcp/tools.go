package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/id"
)

type toolHandler func(ctx context.Context, c *client.Client, a *argReader) (any, error)

type toolSpec struct {
	Name            string
	Description     string
	InputSchema     map[string]any
	handler         toolHandler
	allowed         map[string]bool
	requiresProject bool
}

func newTool(name, description string, properties map[string]any, required []string, handler toolHandler) toolSpec {
	allowed := make(map[string]bool, len(properties))
	for key := range properties {
		allowed[key] = true
	}
	req := make([]string, len(required))
	copy(req, required)
	requiresProject := false
	for _, field := range required {
		if field == "project_id" {
			requiresProject = true
			break
		}
	}
	return toolSpec{
		Name:        name,
		Description: description,
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           properties,
			"required":             req,
			"additionalProperties": false,
		},
		handler:         handler,
		allowed:         allowed,
		requiresProject: requiresProject,
	}
}

func stringProp(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func enumProp(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": description, "enum": values}
}

func boolProp(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

func integerProp(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func integerPropMin(description string, minimum int) map[string]any {
	return map[string]any{"type": "integer", "description": description, "minimum": minimum}
}

func integerPropRange(description string, minimum, maximum int) map[string]any {
	return map[string]any{"type": "integer", "description": description, "minimum": minimum, "maximum": maximum}
}

func leaseTTLProp() map[string]any {
	prop := integerPropRange("Lease duration in seconds (default 60 when omitted, maximum 86400).", 1, 86400)
	prop["default"] = 60
	return prop
}

func stringArrayProp(description string, minItems int) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": description,
		"items":       map[string]any{"type": "string"},
		"minItems":    minItems,
	}
}

func linksProp() map[string]any {
	return map[string]any{
		"type":        "array",
		"description": "Optional outgoing evidence links from the memory anchor.",
		"items": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"to_kind":  enumProp("Target anchor kind (normalized case-insensitively).", "memory", "task", "handoff", "file", "symbol", "service", "artifact"),
				"to_ref":   stringProp("Target anchor reference."),
				"relation": stringProp("Edge relation type."),
				"evidence": stringProp("Evidence supporting the link."),
			},
			"required": []string{"to_kind", "to_ref", "relation", "evidence"},
		},
	}
}

func workflowDefinitionProp() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Workflow definition: initial_state, states [{name, wip_limit?}], transitions [{from, to}].",
		"properties": map[string]any{
			"initial_state": stringProp("Initial workflow state."),
			"states": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"name":      stringProp("State name."),
						"wip_limit": integerPropMin("Optional WIP limit (>= 1).", 1),
					},
					"required": []string{"name"},
				},
			},
			"transitions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"from": stringProp("Source state."),
						"to":   stringProp("Destination state."),
					},
					"required": []string{"from", "to"},
				},
			},
		},
		"required":             []string{"initial_state", "states", "transitions"},
		"additionalProperties": false,
	}
}

func buildTools() []toolSpec {
	return []toolSpec{
		newTool(
			"corvo_context",
			"Build a budgeted, cited context bundle (effective instructions, active lessons, memory citations) for a project query.",
			map[string]any{
				"project_id":          stringProp("Project ID."),
				"query":               stringProp("Optional query used to retrieve memory citations. A blank query skips memory retrieval."),
				"budget_tokens":       integerPropMin("Optional total token budget.", 0),
				"max_memory_snippets": integerPropMin("Optional maximum number of memory snippets.", 0),
				"response_format":     enumProp("Optional response format (default full).", "full", "compact"),
			},
			[]string{"project_id"},
			toolContext,
		),
		newTool(
			"corvo_search",
			"Search project memory using hybrid, lexical, or vector retrieval.",
			map[string]any{
				"project_id":      stringProp("Project ID."),
				"query":           stringProp("Search query."),
				"limit":           integerPropMin("Optional maximum number of hits.", 1),
				"mode":            enumProp("Optional retrieval mode.", "hybrid", "lexical", "vector"),
				"include_content": boolProp("Include full chunk text in each hit; default returns snippets only."),
			},
			[]string{"project_id", "query"},
			toolSearch,
		),
		newTool(
			"corvo_memory_get",
			"Get the current head of a versioned memory key in a project.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"key":        stringProp("Memory key."),
			},
			[]string{"project_id", "key"},
			toolMemoryGet,
		),
		newTool(
			"corvo_memory_store",
			"Create or update a versioned memory key with optimistic concurrency. Stale updates return conflict details including a diff; force is never enabled implicitly.",
			map[string]any{
				"project_id":           stringProp("Project ID."),
				"key":                  stringProp("Memory key."),
				"content":              stringProp("Canonical memory content."),
				"rationale":            stringProp("Why this memory is being stored or changed."),
				"digest":               stringProp("Optional content digest (computed by the server when omitted)."),
				"expected_parent_hash": stringProp("Optional head hash expected from a prior read for optimistic concurrency."),
				"forced":               boolProp("Explicitly force overwrite despite a stale parent hash (API body field forced)."),
				"force":                boolProp("Deprecated alias for forced; provide only one of forced or force."),
				"skip_redaction":       boolProp("Store content verbatim for trusted documentation ingestion; default false redacts recognized secrets."),
				"links":                linksProp(),
			},
			[]string{"project_id", "key", "content", "rationale"},
			toolMemoryStore,
		),
		newTool(
			"corvo_workflow_get",
			"Get the current project workflow definition.",
			map[string]any{
				"project_id": stringProp("Project ID."),
			},
			[]string{"project_id"},
			toolWorkflowGet,
		),
		newTool(
			"corvo_workflow_set",
			"Create or update a project workflow definition (admin human actor required).",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"name":       stringProp("Workflow name."),
				"definition": workflowDefinitionProp(),
			},
			[]string{"project_id", "name", "definition"},
			toolWorkflowSet,
		),
		newTool(
			"corvo_task_list",
			"List tasks in a project with optional filters.",
			map[string]any{
				"project_id":            stringProp("Project ID."),
				"status":                stringProp("Optional workflow status filter."),
				"assignee_principal_id": stringProp("Optional assignee principal filter."),
				"parent_task_id":        stringProp("Optional parent task filter."),
				"limit":                 integerPropMin("Optional maximum tasks to return (default server limit).", 1),
				"offset":                integerPropMin("Optional pagination offset.", 0),
			},
			[]string{"project_id"},
			toolTaskList,
		),
		newTool(
			"corvo_task_create",
			"Create a task in a project.",
			map[string]any{
				"project_id":            stringProp("Project ID."),
				"title":                 stringProp("Task title."),
				"description":           stringProp("Optional task description."),
				"priority":              integerProp("Optional task priority."),
				"parent_task_id":        stringProp("Optional parent task ID for a subtask."),
				"assignee_principal_id": stringProp("Optional assignee principal ID."),
				"due_at":                stringProp("Optional RFC3339 due timestamp."),
			},
			[]string{"project_id", "title"},
			toolTaskCreate,
		),
		newTool(
			"corvo_task_claim",
			"Claim a specific task or the next claimable task in a project using a lease.",
			map[string]any{
				"project_id":        stringProp("Project ID."),
				"task_id":           stringProp("Optional specific task ID to claim."),
				"lease_ttl_seconds": leaseTTLProp(),
			},
			[]string{"project_id"},
			toolTaskClaim,
		),
		newTool(
			"corvo_task_transition",
			"Transition a task to another workflow status.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"task_id":    stringProp("Task ID."),
				"to_status":  stringProp("Destination workflow status."),
				"lease_id":   stringProp("Optional active lease ID authorizing the transition."),
				"rationale":  stringProp("Optional rationale for the transition."),
			},
			[]string{"project_id", "task_id", "to_status"},
			toolTaskTransition,
		),
		newTool(
			"corvo_task_renew",
			"Renew the active lease for a claimed task.",
			map[string]any{
				"project_id":  stringProp("Project ID."),
				"task_id":     stringProp("Task ID."),
				"lease_id":    stringProp("Active lease ID."),
				"ttl_seconds": integerPropRange("New lease duration in seconds (1..86400).", 1, 86400),
			},
			[]string{"project_id", "task_id", "lease_id", "ttl_seconds"},
			toolTaskRenew,
		),
		newTool(
			"corvo_task_handoff",
			"Record a task handoff with at least one evidence item, optionally completing the task with a status transition.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"task_id":    stringProp("Task ID."),
				"lease_id":   stringProp("Active lease ID for the task."),
				"outcome":    stringProp("Handoff outcome."),
				"summary":    stringProp("Handoff summary."),
				"evidence":   stringArrayProp("Evidence references supporting the handoff (at least one).", 1),
				"complete":   boolProp("Whether to complete the task atomically with a status transition."),
				"to_status":  stringProp("Destination status when complete is true."),
			},
			[]string{"project_id", "task_id", "lease_id", "outcome", "summary", "evidence"},
			toolTaskHandoff,
		),
		newTool(
			"corvo_capture",
			"Record a structured, redacted capture observation for a project.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"source":     enumProp("Capture source.", "manual", "automatic", "mcp", "cli", "hook", "task", "session"),
				"kind":       stringProp("Capture kind."),
				"summary":    stringProp("Short capture summary."),
				"content":    stringProp("Capture content."),
				"metadata": map[string]any{
					"type":                 "object",
					"description":          "Optional structured metadata.",
					"additionalProperties": true,
				},
			},
			[]string{"project_id", "source", "kind", "summary", "content"},
			toolCapture,
		),
		newTool(
			"corvo_feedback",
			"Record explicit feedback (accepted, rejected, or corrected) for a target in a project.",
			map[string]any{
				"project_id":  stringProp("Project ID."),
				"target_type": stringProp("Target type."),
				"target_id":   stringProp("Target ID."),
				"outcome":     enumProp("Feedback outcome.", "accepted", "rejected", "corrected"),
				"note":        stringProp("Feedback note."),
			},
			[]string{"project_id", "target_type", "target_id", "outcome", "note"},
			toolFeedback,
		),
		newTool(
			"corvo_mistake",
			"Record a structured mistake with root cause, correction, recurrence trigger, and verification.",
			map[string]any{
				"project_id":         stringProp("Project ID."),
				"task_id":            stringProp("Optional related task ID."),
				"run_id":             stringProp("Optional agent run ID."),
				"root_cause":         stringProp("Root cause of the mistake."),
				"correction":         stringProp("Correction applied."),
				"recurrence_trigger": stringProp("Condition that may trigger recurrence."),
				"verification":       stringProp("How the correction was verified."),
				"scope":              enumProp("Optional mistake scope.", "project", "workspace", "org"),
			},
			[]string{"project_id", "root_cause", "correction", "recurrence_trigger", "verification"},
			toolMistake,
		),
		newTool(
			"corvo_mistake_status",
			"Update a mistake record lifecycle status (open, resolved, verified, retired).",
			map[string]any{
				"mistake_id": stringProp("Mistake record ID."),
				"status":     enumProp("Destination status.", "open", "resolved", "verified", "retired"),
			},
			[]string{"mistake_id", "status"},
			toolMistakeStatus,
		),
		newTool(
			"corvo_lesson_propose",
			"Propose a reviewable lesson candidate from verified evidence. Lessons never rewrite canonical memory and require human review.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"title":      stringProp("Short lesson title."),
				"rule":       stringProp("Actionable rule to follow."),
				"condition":  stringProp("Condition or trigger where the rule applies."),
				"evidence":   stringArrayProp("Evidence references supporting the lesson (at least one).", 1),
				"scope":      enumProp("Optional lesson scope (default project).", "project", "workspace", "org"),
				"expires_at": stringProp("Optional RFC3339 expiration timestamp."),
			},
			[]string{"project_id", "title", "rule", "condition", "evidence"},
			toolLessonPropose,
		),
		newTool(
			"corvo_instructions_effective",
			"List effective instructions in precedence order, optionally scoped to a workspace or project.",
			map[string]any{
				"workspace_id": stringProp("Optional workspace ID."),
				"project_id":   stringProp("Optional project ID."),
			},
			nil,
			toolInstructionsEffective,
		),
		newTool(
			"corvo_lessons_active",
			"List active lessons, optionally scoped to a workspace or project.",
			map[string]any{
				"workspace_id": stringProp("Optional workspace ID."),
				"project_id":   stringProp("Optional project ID."),
			},
			nil,
			toolLessonsActive,
		),
		newTool(
			"corvo_confirmation_request",
			"Record a destructive action request. Human actors always resolve as interactive/verified blocking confirmations; autonomous modes require an agent principal with an agent profile and record the action for later review. This tool never approves or executes the action.",
			map[string]any{
				"workspace_id":   stringProp("Optional workspace ID."),
				"project_id":     stringProp("Optional project ID."),
				"action_type":    stringProp("Destructive action type."),
				"action_digest":  stringProp("Canonical digest of the action payload."),
				"target_type":    stringProp("Target resource type."),
				"target_id":      stringProp("Target resource ID."),
				"target_version": stringProp("Target resource version."),
				"execution_mode": stringProp("Advisory client execution mode; the server derives the effective mode from the authenticated principal/agent profile."),
				"mode_source":    enumProp("Optional advisory provenance of the execution mode.", "declared", "verified"),
				"expires_at":     stringProp("Optional RFC3339 expiration timestamp."),
			},
			[]string{"action_type", "action_digest", "target_type", "target_id", "target_version", "execution_mode"},
			toolConfirmationRequest,
		),
		newTool(
			"corvo_captures_list",
			"List capture events in a project with optional source, kind, status, order, limit, and offset filters.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"source":     stringProp("Optional source filter (e.g. automatic, task, hook)."),
				"kind":       stringProp("Optional kind filter (e.g. finding, tool_error, task_handoff)."),
				"status":     stringProp("Optional status filter."),
				"order":      enumProp("Optional sort order by created_at (default desc).", "asc", "desc"),
				"limit":      integerPropMin("Optional maximum captures to return.", 1),
				"offset":     integerPropMin("Optional pagination offset.", 0),
			},
			[]string{"project_id"},
			toolCapturesList,
		),
		newTool(
			"corvo_lessons_proposed",
			"List proposed lesson candidates awaiting human review.",
			map[string]any{
				"project_id": stringProp("Optional project ID filter."),
				"limit":      integerPropMin("Optional maximum lessons to return.", 1),
				"offset":     integerPropMin("Optional pagination offset.", 0),
			},
			nil,
			toolLessonsProposed,
		),
		newTool(
			"corvo_mistakes_list",
			"List recorded mistakes in a project with optional status filter and pagination.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"status":     enumProp("Optional mistake status filter.", "open", "resolved", "verified", "retired"),
				"limit":      integerPropMin("Optional maximum mistakes to return.", 1),
				"offset":     integerPropMin("Optional pagination offset.", 0),
			},
			[]string{"project_id"},
			toolMistakesList,
		),
		newTool(
			"corvo_feedback_list",
			"List recorded feedback entries in a project with optional outcome filter and pagination.",
			map[string]any{
				"project_id": stringProp("Project ID."),
				"outcome":    enumProp("Optional feedback outcome filter.", "accepted", "rejected", "corrected"),
				"limit":      integerPropMin("Optional maximum feedback entries to return.", 1),
				"offset":     integerPropMin("Optional pagination offset.", 0),
			},
			[]string{"project_id"},
			toolFeedbackList,
		),
		newTool(
			"corvo_code_status",
			"Detect project languages and report whether LSP language servers are installed for local code intelligence. Missing supported servers are installed automatically on first code tool use.",
			map[string]any{
				"path": stringProp("Optional repository or directory path (default current working directory)."),
			},
			nil,
			toolCodeStatus,
		),
		newTool(
			"corvo_code_symbols",
			"Get LSP document symbols for a file (path is a file and query omitted), or search workspace symbols across the LSP workspace.",
			map[string]any{
				"path":     stringProp("Optional file or workspace directory path (default current working directory)."),
				"query":    stringProp("Optional symbol query for workspace symbol search."),
				"language": enumProp("Optional language override.", "go", "typescript", "python", "elixir", "dart", "rust"),
				"limit":    integerPropMin("Optional maximum workspace symbols to return.", 1),
			},
			nil,
			toolCodeSymbols,
		),
		newTool(
			"corvo_code_find_symbol",
			"Find symbols by name across an LSP workspace. Uses automatic language detection and on-demand language server installation.",
			map[string]any{
				"query":    stringProp("Symbol name or substring to find."),
				"path":     stringProp("Optional file or workspace directory path (default current working directory)."),
				"language": enumProp("Optional language override.", "go", "typescript", "python", "elixir", "dart", "rust"),
				"limit":    integerPropMin("Optional maximum symbols to return.", 1),
			},
			[]string{"query"},
			toolCodeFindSymbol,
		),
		newTool(
			"corvo_code_references",
			"Find LSP references for the symbol at a 1-based line/character position or by symbol name in a file.",
			map[string]any{
				"path":                stringProp("Source file path."),
				"line":                integerPropMin("Optional 1-based line number.", 1),
				"character":           integerPropMin("Optional 1-based character/column number.", 1),
				"symbol":              stringProp("Optional symbol name to resolve inside the file."),
				"include_declaration": boolProp("Include the declaration in results (default true)."),
			},
			[]string{"path"},
			toolCodeReferences,
		),
		newTool(
			"corvo_code_definition",
			"Go to the LSP definition for a symbol at a 1-based line/character position or by symbol name in a file.",
			map[string]any{
				"path":      stringProp("Source file path."),
				"line":      integerPropMin("Optional 1-based line number.", 1),
				"character": integerPropMin("Optional 1-based character/column number.", 1),
				"symbol":    stringProp("Optional symbol name to resolve inside the file."),
			},
			[]string{"path"},
			toolCodeDefinition,
		),
		newTool(
			"corvo_code_hover",
			"Get LSP hover documentation/type information for a symbol at a 1-based line/character position or by symbol name in a file.",
			map[string]any{
				"path":      stringProp("Source file path."),
				"line":      integerPropMin("Optional 1-based line number.", 1),
				"character": integerPropMin("Optional 1-based character/column number.", 1),
				"symbol":    stringProp("Optional symbol name to resolve inside the file."),
			},
			[]string{"path"},
			toolCodeHover,
		),
		newTool(
			"corvo_code_diagnostics",
			"Get LSP diagnostics for a source file from the detected language server.",
			map[string]any{
				"path": stringProp("Source file path."),
			},
			[]string{"path"},
			toolCodeDiagnostics,
		),
	}
}

func (s *Server) toolDescriptors() []map[string]any {
	out := make([]map[string]any, 0, len(s.tools))
	for i := range s.tools {
		out = append(out, map[string]any{
			"name":        s.tools[i].Name,
			"description": s.tools[i].Description,
			"inputSchema": s.tools[i].InputSchema,
		})
	}
	return out
}

func toolContext(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if value, ok, err := a.optionalString("query"); err != nil {
		return nil, err
	} else if ok {
		body["query"] = value
	}
	if value, ok, err := a.optionalInt("budget_tokens"); err != nil {
		return nil, err
	} else if ok {
		if value < 0 {
			return nil, paramErrorf("argument %q must be >= 0", "budget_tokens")
		}
		body["budget_tokens"] = value
	}
	if value, ok, err := a.optionalInt("max_memory_snippets"); err != nil {
		return nil, err
	} else if ok {
		if value < 0 {
			return nil, paramErrorf("argument %q must be >= 0", "max_memory_snippets")
		}
		body["max_memory_snippets"] = value
	}
	if value, ok, err := a.optionalString("response_format"); err != nil {
		return nil, err
	} else if ok {
		if err := requireEnum("response_format", value, "full", "compact"); err != nil {
			return nil, err
		}
		body["response_format"] = value
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/context-bundle", nil, body)
}

func toolSearch(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	query, err := a.requireString("query")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"query": query}
	if value, ok, err := a.optionalInt("limit"); err != nil {
		return nil, err
	} else if ok {
		if value < 1 {
			return nil, paramErrorf("argument %q must be >= 1", "limit")
		}
		body["limit"] = value
	}
	if value, ok, err := a.optionalString("mode"); err != nil {
		return nil, err
	} else if ok {
		if err := requireEnum("mode", value, "hybrid", "lexical", "vector"); err != nil {
			return nil, err
		}
		body["mode"] = value
	}
	if value, ok, err := a.optionalBool("include_content"); err != nil {
		return nil, err
	} else if ok {
		body["include_content"] = value
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/search", nil, body)
}

func toolMemoryGet(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	key, err := a.requireString("key")
	if err != nil {
		return nil, err
	}
	query := url.Values{"key": {key}}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/memories/by-key", query, nil)
}

func toolMemoryStore(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	key, err := a.requireString("key")
	if err != nil {
		return nil, err
	}
	content, err := a.requireString("content")
	if err != nil {
		return nil, err
	}
	rationale, err := a.requireString("rationale")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"key":       key,
		"content":   content,
		"rationale": rationale,
	}
	if value, ok, err := a.optionalString("digest"); err != nil {
		return nil, err
	} else if ok {
		body["digest"] = value
	}
	if value, ok, err := a.optionalString("expected_parent_hash"); err != nil {
		return nil, err
	} else if ok {
		body["expected_parent_hash"] = value
	}
	forced, forcedSet, err := a.optionalBool("forced")
	if err != nil {
		return nil, err
	}
	force, forceSet, err := a.optionalBool("force")
	if err != nil {
		return nil, err
	}
	if forcedSet && forceSet {
		return nil, paramErrorf("provide only one of %q or %q", "forced", "force")
	}
	if forcedSet {
		body["forced"] = forced
	} else if forceSet {
		body["forced"] = force
	}
	if skip, ok, err := a.optionalBool("skip_redaction"); err != nil {
		return nil, err
	} else if ok {
		body["skip_redaction"] = skip
	}
	if links, ok, err := a.optionalLinks("links"); err != nil {
		return nil, err
	} else if ok {
		body["links"] = links
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/memories", nil, body)
}

func toolWorkflowGet(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/workflow", nil, nil)
}

func toolWorkflowSet(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	name, err := a.requireString("name")
	if err != nil {
		return nil, err
	}
	definition, err := a.requireObject("definition")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"name":       name,
		"definition": definition,
	}
	return doJSON(ctx, c, http.MethodPut, "/v1/projects/"+url.PathEscape(projectID)+"/workflow", nil, body)
}

func toolTaskList(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	for _, field := range []string{"status", "assignee_principal_id", "parent_task_id"} {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok && value != "" {
			query.Set(field, value)
		}
	}
	if limit, ok, err := a.optionalInt("limit"); err != nil {
		return nil, err
	} else if ok {
		if limit < 1 {
			return nil, paramErrorf("limit must be at least 1")
		}
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	if offset, ok, err := a.optionalInt("offset"); err != nil {
		return nil, err
	} else if ok {
		if offset < 0 {
			return nil, paramErrorf("offset must not be negative")
		}
		query.Set("offset", fmt.Sprintf("%d", offset))
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/tasks", query, nil)
}

func toolTaskCreate(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	title, err := a.requireString("title")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"title": title}
	if value, ok, err := a.optionalString("description"); err != nil {
		return nil, err
	} else if ok {
		body["description"] = value
	}
	if value, ok, err := a.optionalInt("priority"); err != nil {
		return nil, err
	} else if ok {
		body["priority"] = value
	}
	for _, field := range []string{"parent_task_id", "assignee_principal_id", "due_at"} {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok {
			body[field] = value
		}
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/tasks", nil, body)
}

func toolTaskClaim(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"lease_ttl_seconds": 60}
	if value, ok, err := a.optionalString("task_id"); err != nil {
		return nil, err
	} else if ok {
		body["task_id"] = value
	}
	if value, ok, err := a.optionalInt("lease_ttl_seconds"); err != nil {
		return nil, err
	} else if ok {
		if value <= 0 || value > 86400 {
			return nil, paramErrorf("argument %q must be between 1 and 86400", "lease_ttl_seconds")
		}
		body["lease_ttl_seconds"] = value
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/tasks/claim", nil, body)
}

func toolTaskTransition(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	taskID, err := a.requireString("task_id")
	if err != nil {
		return nil, err
	}
	toStatus, err := a.requireString("to_status")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"to_status": toStatus}
	for _, field := range []string{"lease_id", "rationale"} {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok {
			body[field] = value
		}
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/tasks/"+url.PathEscape(taskID)+"/transition", nil, body)
}

func toolTaskHandoff(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	taskID, err := a.requireString("task_id")
	if err != nil {
		return nil, err
	}
	leaseID, err := a.requireString("lease_id")
	if err != nil {
		return nil, err
	}
	outcome, err := a.requireString("outcome")
	if err != nil {
		return nil, err
	}
	summary, err := a.requireString("summary")
	if err != nil {
		return nil, err
	}
	evidence, err := a.requireStringArray("evidence", 1)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"lease_id": leaseID,
		"outcome":  outcome,
		"summary":  summary,
		"evidence": evidence,
	}
	if value, ok, err := a.optionalBool("complete"); err != nil {
		return nil, err
	} else if ok {
		body["complete"] = value
	}
	if value, ok, err := a.optionalString("to_status"); err != nil {
		return nil, err
	} else if ok {
		body["to_status"] = value
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/tasks/"+url.PathEscape(taskID)+"/handoffs", nil, body)
}

func toolTaskRenew(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	taskID, err := a.requireString("task_id")
	if err != nil {
		return nil, err
	}
	leaseID, err := a.requireString("lease_id")
	if err != nil {
		return nil, err
	}
	ttl, err := a.requireInt("ttl_seconds")
	if err != nil {
		return nil, err
	}
	if ttl <= 0 || ttl > 86400 {
		return nil, paramErrorf("argument %q must be between 1 and 86400", "ttl_seconds")
	}
	body := map[string]any{"lease_id": leaseID, "ttl_seconds": ttl}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/tasks/"+url.PathEscape(taskID)+"/lease/renew", nil, body)
}

func toolMistakeStatus(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	mistakeID, err := a.requireString("mistake_id")
	if err != nil {
		return nil, err
	}
	status, err := a.requireString("status")
	if err != nil {
		return nil, err
	}
	if err := requireEnum("status", status, "open", "resolved", "verified", "retired"); err != nil {
		return nil, err
	}
	body := map[string]any{"status": status}
	return doJSON(ctx, c, http.MethodPatch, "/v1/mistakes/"+url.PathEscape(mistakeID)+"/status", nil, body)
}

func toolLessonPropose(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	title, err := a.requireString("title")
	if err != nil {
		return nil, err
	}
	rule, err := a.requireString("rule")
	if err != nil {
		return nil, err
	}
	condition, err := a.requireString("condition")
	if err != nil {
		return nil, err
	}
	evidence, err := a.requireStringArray("evidence", 1)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"title":     title,
		"rule":      rule,
		"condition": condition,
		"evidence":  evidence,
	}
	if scope, ok, err := a.optionalString("scope"); err != nil {
		return nil, err
	} else if ok && scope != "" {
		if err := requireEnum("scope", scope, "project", "workspace", "org"); err != nil {
			return nil, err
		}
		body["scope"] = scope
	}
	if expiresAt, ok, err := a.optionalString("expires_at"); err != nil {
		return nil, err
	} else if ok && expiresAt != "" {
		body["expires_at"] = expiresAt
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/lessons", nil, body)
}

func toolCapture(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	source, err := a.requireString("source")
	if err != nil {
		return nil, err
	}
	if err := requireEnum("source", source, "manual", "automatic", "mcp", "cli", "hook", "task", "session"); err != nil {
		return nil, err
	}
	kind, err := a.requireString("kind")
	if err != nil {
		return nil, err
	}
	summary, err := a.requireString("summary")
	if err != nil {
		return nil, err
	}
	content, err := a.requireString("content")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"source":  source,
		"kind":    kind,
		"summary": summary,
		"content": content,
	}
	if metadata, ok, err := a.optionalObject("metadata"); err != nil {
		return nil, err
	} else if ok {
		body["metadata"] = metadata
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/captures", nil, body)
}

func toolFeedback(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	targetType, err := a.requireString("target_type")
	if err != nil {
		return nil, err
	}
	targetID, err := a.requireString("target_id")
	if err != nil {
		return nil, err
	}
	outcome, err := a.requireString("outcome")
	if err != nil {
		return nil, err
	}
	if err := requireEnum("outcome", outcome, "accepted", "rejected", "corrected"); err != nil {
		return nil, err
	}
	note, err := a.requireString("note")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"target_type": targetType,
		"target_id":   targetID,
		"outcome":     outcome,
		"note":        note,
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/feedback", nil, body)
}

func toolMistake(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	rootCause, err := a.requireString("root_cause")
	if err != nil {
		return nil, err
	}
	correction, err := a.requireString("correction")
	if err != nil {
		return nil, err
	}
	recurrenceTrigger, err := a.requireString("recurrence_trigger")
	if err != nil {
		return nil, err
	}
	verification, err := a.requireString("verification")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"root_cause":         rootCause,
		"correction":         correction,
		"recurrence_trigger": recurrenceTrigger,
		"verification":       verification,
	}
	for _, field := range []string{"task_id", "run_id", "scope"} {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok {
			body[field] = value
		}
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/mistakes", nil, body)
}

func queryFromOptional(a *argReader, fields ...string) (url.Values, error) {
	query := url.Values{}
	for _, field := range fields {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok && value != "" {
			query.Set(field, value)
		}
	}
	return query, nil
}

func toolInstructionsEffective(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	query, err := queryFromOptional(a, "workspace_id", "project_id")
	if err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/instructions/effective", query, nil)
}

func toolLessonsActive(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	query, err := queryFromOptional(a, "workspace_id", "project_id")
	if err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/lessons/active", query, nil)
}

func appendPagination(a *argReader, query url.Values) error {
	if limit, ok, err := a.optionalInt("limit"); err != nil {
		return err
	} else if ok {
		if limit < 1 {
			return paramErrorf("limit must be at least 1")
		}
		query.Set("limit", fmt.Sprintf("%d", limit))
	}
	if offset, ok, err := a.optionalInt("offset"); err != nil {
		return err
	} else if ok {
		if offset < 0 {
			return paramErrorf("offset must not be negative")
		}
		query.Set("offset", fmt.Sprintf("%d", offset))
	}
	return nil
}

func toolCapturesList(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	query, err := queryFromOptional(a, "source", "kind", "status", "order")
	if err != nil {
		return nil, err
	}
	if err := appendPagination(a, query); err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/captures", query, nil)
}

func toolLessonsProposed(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	query, err := queryFromOptional(a, "project_id")
	if err != nil {
		return nil, err
	}
	if err := appendPagination(a, query); err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/lessons/proposed", query, nil)
}

func toolMistakesList(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	query, err := queryFromOptional(a, "status")
	if err != nil {
		return nil, err
	}
	if err := appendPagination(a, query); err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/mistakes", query, nil)
}

func toolFeedbackList(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	projectID, err := a.requireString("project_id")
	if err != nil {
		return nil, err
	}
	query, err := queryFromOptional(a, "outcome")
	if err != nil {
		return nil, err
	}
	if err := appendPagination(a, query); err != nil {
		return nil, err
	}
	return doJSON(ctx, c, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/feedback", query, nil)
}

func toolConfirmationRequest(ctx context.Context, c *client.Client, a *argReader) (any, error) {
	actionType, err := a.requireString("action_type")
	if err != nil {
		return nil, err
	}
	actionDigest, err := a.requireString("action_digest")
	if err != nil {
		return nil, err
	}
	targetType, err := a.requireString("target_type")
	if err != nil {
		return nil, err
	}
	targetID, err := a.requireString("target_id")
	if err != nil {
		return nil, err
	}
	targetVersion, err := a.requireString("target_version")
	if err != nil {
		return nil, err
	}
	executionMode, err := a.requireString("execution_mode")
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"action_type":    actionType,
		"action_digest":  actionDigest,
		"target_type":    targetType,
		"target_id":      targetID,
		"target_version": targetVersion,
		"execution_mode": executionMode,
	}
	for _, field := range []string{"workspace_id", "project_id"} {
		value, ok, err := a.optionalString(field)
		if err != nil {
			return nil, err
		}
		if ok {
			body[field] = value
		}
	}
	if modeSource, ok, err := a.optionalString("mode_source"); err != nil {
		return nil, err
	} else if ok {
		if err := requireEnum("mode_source", modeSource, "declared", "verified"); err != nil {
			return nil, err
		}
		body["mode_source"] = modeSource
	}
	if value, ok, err := a.optionalString("expires_at"); err != nil {
		return nil, err
	} else if ok {
		body["expires_at"] = value
	}
	return doJSON(ctx, c, http.MethodPost, "/v1/confirmations", nil, body)
}

func doJSON(ctx context.Context, c *client.Client, method, path string, query url.Values, body any) (any, error) {
	data, err := c.Do(ctx, method, path, query, body)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	value, err := decodeJSONValue(trimmed)
	if err != nil {
		return nil, fmt.Errorf("decode Corvo API response: %w", err)
	}
	return value, nil
}

var errToolPanic = errors.New("mcp: tool panic")

func invokeTool(ctx context.Context, c *client.Client, handler toolHandler, a *argReader) (result any, err error) {
	defer func() {
		if recover() != nil {
			result = nil
			err = errToolPanic
		}
	}()
	return handler(ctx, c, a)
}

func specAcceptsProject(spec *toolSpec) bool {
	if spec == nil {
		return false
	}
	props, ok := spec.InputSchema["properties"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = props["project_id"]
	return ok
}

func hasNonBlankArg(args map[string]any, name string) bool {
	raw, ok := args[name]
	if !ok || raw == nil {
		return false
	}
	value, ok := raw.(string)
	if !ok {
		return true
	}
	return strings.TrimSpace(value) != ""
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: params with name and arguments are required"}
	}
	value, err := decodeJSONValue(trimmed)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: params must be an object"}
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: params must be an object"}
	}

	rawName, ok := obj["name"]
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: missing required parameter \"name\""}
	}
	name, ok := rawName.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: parameter \"name\" must be a nonblank string"}
	}
	spec := s.toolByName[name]
	if spec == nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("Invalid params: unknown tool %q", name)}
	}

	args := map[string]any{}
	if rawArgs, exists := obj["arguments"]; exists {
		argObj, ok := rawArgs.(map[string]any)
		if !ok {
			return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: parameter \"arguments\" must be an object"}
		}
		args = argObj
	}
	if s.defaultProjectID != "" && specAcceptsProject(spec) {
		raw, exists := args["project_id"]
		absent := !exists || raw == nil
		if exists && raw != nil {
			if value, ok := raw.(string); ok {
				absent = strings.TrimSpace(value) == ""
			}
		}
		if absent && !spec.requiresProject && hasNonBlankArg(args, "workspace_id") {
			// An explicit workspace scope keeps its workspace/org-wide semantics.
			absent = false
		}
		if absent {
			copied := make(map[string]any, len(args)+1)
			for k, v := range args {
				copied[k] = v
			}
			copied["project_id"] = s.defaultProjectID
			args = copied
		}
	}
	reader, err := newArgReader(spec, args)
	if err != nil {
		return nil, rpcErrorFromParam(err)
	}

	reqCtx := ctx
	requestID := ""
	if generated, idErr := id.New(id.PrefixRequest); idErr == nil {
		requestID = generated
		reqCtx = client.WithRequestID(ctx, requestID)
	}

	result, err := invokeTool(reqCtx, s.client, spec.handler, reader)
	if err != nil {
		var pe *paramError
		if errors.As(err, &pe) {
			return nil, rpcErrorFromParam(pe)
		}
		return toolErrorResult(requestID, err), nil
	}
	success, marshalErr := toolSuccessResult(result)
	if marshalErr != nil {
		return toolErrorResult(requestID, marshalErr), nil
	}
	return success, nil
}

func rpcErrorFromParam(err error) *rpcError {
	var pe *paramError
	if errors.As(err, &pe) {
		return &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + pe.msg}
	}
	return &rpcError{Code: codeInvalidParams, Message: "Invalid params: " + err.Error()}
}

func toolSuccessResult(value any) (any, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": string(payload)},
		},
		"isError": false,
	}, nil
}

func toolErrorResult(requestID string, err error) map[string]any {
	envelope := map[string]any{}
	if codeErr, ok := isCodeintelError(err); ok {
		retryable := codeErr.Code == "lsp_connection_closed" || codeErr.Code == "diagnostics_timeout" || codeErr.Code == "install_failed"
		envelope["code"] = codeErr.Code
		envelope["message"] = codeErr.Message
		envelope["details"] = codeErr.Details
		envelope["retryable"] = retryable
		envelope["request_id"] = requestID
		payload, marshalErr := json.Marshal(map[string]any{"error": envelope})
		if marshalErr != nil {
			payload = []byte(`{"error":{"code":"internal","message":"internal error while executing Corvo API request","details":null,"retryable":false,"request_id":""}}`)
		}
		return map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": string(payload)},
			},
			"isError": true,
		}
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		rid := strings.TrimSpace(apiErr.RequestID)
		if rid == "" {
			rid = requestID
		}
		code := apiErr.Code
		if code == "" {
			code = "http_error"
		}
		message := apiErr.Message
		if message == "" {
			message = "request failed"
		}
		envelope["code"] = code
		envelope["message"] = message
		envelope["details"] = apiErr.Details
		envelope["retryable"] = apiErr.Retryable
		envelope["request_id"] = rid
		envelope["status"] = apiErr.StatusCode
	} else {
		envelope["code"] = "internal"
		envelope["message"] = "internal error while executing Corvo API request"
		envelope["details"] = nil
		envelope["retryable"] = false
		envelope["request_id"] = requestID
	}
	payload, marshalErr := json.Marshal(map[string]any{"error": envelope})
	if marshalErr != nil {
		payload = []byte(`{"error":{"code":"internal","message":"internal error while executing Corvo API request","details":null,"retryable":false,"request_id":""}}`)
	}
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": string(payload)},
		},
		"isError": true,
	}
}
