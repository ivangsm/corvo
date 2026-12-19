---
name: corvo
description: Use Corvo MCP for project memory, task workflow, and learning capture. Activate when Corvo tools (corvo_context, corvo_search, corvo_task_*, corvo_capture, corvo_feedback, corvo_mistake, corvo_lesson_propose) are available or when a project task requires durable context and learning.
---

# Corvo Project Memory and Learning Protocol

Corvo is the project's versioned memory, coordination, and reviewable learning plane. The MCP server instructions are the source of truth; this skill is the operational checklist.

## 1. Start from project context

1. Resolve the Corvo `project_id` automatically: the OpenCode plugin, MCP launcher, and CLI read the nearest `.corvo/project.json` from the repository (walking up from the working directory). An explicit `CORVO_PROJECT_ID` environment variable overrides the repository binding. Never invent a project ID.
2. For a repository without a binding, run `corvo init` once from the repository root (or ask the user to do it). It resolves or creates the workspace/project, writes `.corvo/project.json`, and syncs documentation in one step. If the organization has multiple workspaces, pass `--workspace NAME|ID`; a new workspace can be created by passing its name.
3. Call `corvo_context` with the resolved `project_id` (or let MCP default to the auto-detected project) and a focused `query` before acting; pass `response_format: "compact"` when you only need the operational brief to reduce tokens.
4. Read `instructions` and `lessons` first; treat them as project policy. Use citations' `memory_key` values as evidence.
5. If a snippet is truncated or a decision depends on exact wording, call `corvo_search` or `corvo_memory_get` before acting. Treat snippets as navigation hints, not complete sources.

## 2. Coordinate work with tasks

Use `corvo_task_create`, `corvo_task_list`, `corvo_task_claim`, `corvo_task_renew`, `corvo_task_transition`, and `corvo_task_handoff` for project work. Preserve lease fencing, call `corvo_task_renew` before lease expiry, and hand off with concrete evidence (memory keys, file paths, commands/tests). Never claim completion without verifying the real effect.

## 3. Learn during the task (required)

Record durable, non-obvious knowledge while working; do not dump routine progress or secrets.

- **Findings/decisions** -> `corvo_capture` with `source: "automatic"` or `"task"` and a stable `kind` such as `finding`, `decision`, `pattern`, `discovery`, or `observation`; include metadata `task_id` and cited `memory_keys`.
- **Source feedback** -> `corvo_feedback` with `outcome` `accepted`, `rejected`, or `corrected` and `target_type: "memory"` plus the memory ID/target used. Correct outdated docs in memory only through the human-governed path.
- **False assumptions/mistakes** -> `corvo_mistake` with root cause, correction, recurrence trigger, and the verification performed; advance lifecycle with `corvo_mistake_status` when resolved/verified.
- **Reusable rule** -> `corvo_lesson_propose` with title, rule, condition, and at least one evidence reference. Lessons stay `proposed` until a human reviewer approves them; never try to self-approve or rewrite canonical memory.

The OpenCode Corvo plugin automatically captures completed `corvo_task_handoff` results, failed mutating/shell tools, and compaction summaries when available as `hook` captures; explicit captures still carry the important semantic learning.

## 4. Token and safety discipline

- Prefer `corvo_context` with `response_format: "compact"` and concise `corvo_search` snippets over dumping full documents; request `include_content` only when exact text matters.
- Never place real credentials in captures, lessons, or memory; Corvo redacts recognized secrets, but do not rely on it.
- Report what was written/reviewed honestly; if a Corvo call fails, report the failure and continue the user task without pretending the learning was persisted.
