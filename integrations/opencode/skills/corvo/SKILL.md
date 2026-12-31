---
name: corvo
description: Use Corvo MCP for project memory, LSP code intelligence, task workflow, and learning capture. Activate when Corvo tools (corvo_context, corvo_search, corvo_code_*, corvo_task_*, corvo_capture, corvo_feedback, corvo_mistake, corvo_lesson_propose) are available or when a project task requires durable context, code navigation, or learning.
---

# Corvo Project Memory and Learning Protocol

Corvo is the project's versioned memory, coordination, and reviewable learning plane. The MCP server instructions are the source of truth; this skill is the operational checklist.

## 1. Start from project context

1. Resolve the Corvo `project_id` automatically: the OpenCode plugin, MCP launcher, and CLI read the nearest `.corvo/project.json` from the repository (walking up from the working directory). An explicit `CORVO_PROJECT_ID` environment variable overrides the repository binding. The global `~/.config/corvo/opencode.env` fallback applies only outside a git repository; inside an unbound repo the project stays unset. Never invent a project ID and never pass a repository name (for example `birdple-v2`) as `project_id`.
2. For a repository without a binding, run `corvo init` once from the repository root (or ask the user to do it). It resolves or creates the workspace/project, writes `.corvo/project.json`, seeds the default workflow when absent, and syncs documentation in one step. If the organization has multiple workspaces, pass `--workspace NAME|ID`; a new workspace can be created by passing its name.
3. Call `corvo_context` with the resolved `project_id` (or omit it when the tool schema marks `project_id` optional and the MCP `initialize` instructions/plugin hint give the active default) and a focused `query` (`<= 10` terms while remote `corvod` runs without the FTS clause cap) before acting; pass `response_format: "compact"` when you only need the operational brief to reduce tokens.
4. Read `instructions` and `lessons` first; treat them as project policy. Use citations' `memory_key` values as evidence.
5. If a snippet is truncated or a decision depends on exact wording, call `corvo_search` or `corvo_memory_get` before acting. Treat snippets as navigation hints, not complete sources.

## 2. Code intelligence (LSP)

Use `corvo_code_*` tools instead of external LSP MCP servers such as Serena:

- `corvo_code_status` — detect project languages and server readiness.
- `corvo_code_symbols` — document symbols for a file or workspace symbols for a query.
- `corvo_code_find_symbol` — search symbols by name across a workspace.
- `corvo_code_references` / `corvo_code_definition` / `corvo_code_hover` — accept a file plus 1-based `line`/`character`, or a `symbol` name inside the file.
- `corvo_code_diagnostics` — LSP diagnostics for a file.

Language servers (gopls, typescript-language-server, pyright, ElixirLS, Dart SDK, rust-analyzer) are detected from repository markers and installed on demand into the Corvo cache (`CORVO_LSP_CACHE_DIR`, default OS user cache) when first needed. If a server cannot be installed, report the structured error instead of falling back to a different tool silently.

## 3. Coordinate work with tasks

Use `corvo_workflow_get`/`corvo_workflow_set` to inspect or configure the project workflow when needed (workflow changes require an admin human actor). `corvo_task_create` automatically seeds the default `todo`/`in_progress`/`done` workflow when the project has none. Use `corvo_task_create`, `corvo_task_list`, `corvo_task_claim`, `corvo_task_renew`, `corvo_task_transition`, and `corvo_task_handoff` for project work. Preserve lease fencing, call `corvo_task_renew` before lease expiry, and hand off with concrete evidence (memory keys, file paths, commands/tests). Never claim completion without verifying the real effect.

## 4. Learn during the task (required)

Record durable, non-obvious knowledge while working; do not dump routine progress or secrets.

- **Findings/decisions** -> `corvo_capture` with `source: "automatic"` or `"task"` and a stable `kind` such as `finding`, `decision`, `pattern`, `discovery`, or `observation`; include metadata `task_id` and cited `memory_keys`.
- **Source feedback** -> `corvo_feedback` with `outcome` `accepted`, `rejected`, or `corrected` and `target_type: "memory"` plus the memory ID/target used. Correct outdated docs in memory only through the human-governed path.
- **False assumptions/mistakes** -> `corvo_mistake` with root cause, correction, recurrence trigger, and the verification performed; advance lifecycle with `corvo_mistake_status` when resolved/verified.
- **Reusable rule** -> `corvo_lesson_propose` with title, rule, condition, and at least one evidence reference. Lessons stay `proposed` until a human reviewer approves them; never try to self-approve or rewrite canonical memory.

The OpenCode Corvo plugin automatically captures completed `corvo_task_handoff` results, failed shell/command tools (skipping read-only, `corvo_code_*`, `corvo_task_*`, and transient `edit`/`write` retry noise), and compaction summaries from OpenCode V2 `session.compaction.ended` events as `hook` captures; explicit captures still carry the important semantic learning.

## 5. Token and safety discipline

- Prefer `corvo_context` with `response_format: "compact"` and concise `corvo_search` snippets over dumping full documents; request `include_content` only when exact text matters.
- Never place real credentials in captures, lessons, or memory; Corvo redacts recognized secrets, but do not rely on it.
- Report what was written/reviewed honestly; if a Corvo call fails, report the failure and continue the user task without pretending the learning was persisted.
