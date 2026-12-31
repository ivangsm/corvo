# Corvo

**Corvo** is a central server for teams of humans and agents that unifies auditable memory, work coordination, and human supervision under one identity, provenance, and audit model.

- **Engine:** Go 1.27.5 and SurrealDB 4.1.1 (documents, graph, FTS, vectors, and transactions in one engine).
- **Interfaces:** HTTP API `/v1`, `corvo` CLI, `corvo-mcp` stdio MCP server, and web panel at `/app/`.
- **Panel:** Vue 3 + TypeScript + Vite + Tailwind CSS 4, built only with Bun.

## Features

- **Identity, tenancy, RBAC, and token scopes:** organizations, workspaces, projects, human and agent principals, declared agent profiles/parameters, revocable Bearer tokens with optional workspace/project `read` or `write` scopes, and role metadata. Scoped tokens are restricted to their granted workspaces/projects (write implies read); listing principals, reading `/metrics`, backups, token management, and other organization-wide administration require an unscoped token. Administrative operations (workspaces, projects, principals, tokens, workflows, instructions, lesson review, confirmation decisions/reviews, and conflict resolution/governance) require an administrative human (`owner` or `admin` role); members and agents cannot perform them. Self-approval and self-review are rejected (a requester cannot decide/review their own confirmation, a lesson proposer cannot review their own candidate, and conflict requesters cannot resolve as `resolved_by_user`). Corvo authenticates and records provenance; tool permissions for agents remain with the LLM/harness.
- **Versioned memory:** strict OCC with `expected_parent_hash`, stale-revision diff, hash-chained history, archive/restore, provenance, and evidence-backed links.
- **Knowledge graph:** typed anchors (`memory`, `task`, `handoff`, `file`, `symbol`, `service`, `artifact`; kinds are normalized case-insensitively and unknown kinds are rejected) and edges with relation, evidence, source, and active state; traversal by direction, depth, and relation filters.
- **Retrieval:** deterministic chunking, BM25 FTS search with conservative Spanish singular/plural token expansion, HNSW vector search (1536 dimensions), weighted RRF hybrid search, key-match metadata ranking, deduplication of repeated chunks/mirrored documents, and context packs with token budgets and citations. Search returns snippets by default (`include_content` returns full chunk text). Context citations omit duplicated full text, scale the default snippet cap with the remaining budget, and report `omitted_citations_by_budget` versus `omitted_citations_by_snippet_limit`. `context-bundle` and MCP `corvo_context` accept `response_format: "full" | "compact"` (default `full`); `compact` trims storage-only metadata while preserving budget/omission fields and adds `payload_tokens_estimate` for the serialized payload. In `hybrid` mode a missing/mismatched embedder or embedding failure degrades to lexical-only results with warnings; in `vector` mode without an embedder or `query_embedding`, Corvo returns empty hits marked `degraded` with a warning.
- **Embeddings and auto-indexing:** configurable OpenAI-compatible client and a durable worker that consumes the outbox with per-organization cursors, indexes memory stores/restores, and removes archived memory from the index. The API also purges the search index synchronously on archive and best-effort reindexes on restore. Query embeddings are cached per process in a bounded LRU (256 entries, 5-minute TTL; failures and explicit `query_embedding` values are never cached).
- **Documentation sync:** `corvo docs sync` discovers Markdown/MDC documentation under a local root, maps paths to compatible memory keys (`docs/...`, `rules/...`, `serena/...`, `egm/...`, `root/...`), deduplicates identical mirrors, and reports `new`/`changed`/`unchanged`/`stale_or_missing`/`duplicates` without archiving or deleting memories. Dry-run is the default; `--apply` creates/updates memories using `skip_redaction: true` and `expected_parent_hash` for updates (requires an administrative human principal).
- **Work and workflows:** versioned per-project workflow with states, transitions, WIP limits, and immutable versions; tasks/subtasks with manual ordering, priorities, assignees, start/due dates, time estimates, sprint points, colored project tags, comments, task-scoped activity, claim leases with fencing/renewal/reclaim, transitions, and handoffs with evidence (handoff outcome accepts any nonblank string up to 50 characters). Task descriptions and comments support multiline Markdown, rendered as sanitized GitHub-flavored Markdown in the web panel.
- **Time and statistics:** manual entries, timers with ownership, and derived project metrics (status, priority, active/stuck leases, tracked time, handoffs, transitions, average cycle time).
- **Instructions and governance:** prioritized, versioned instructions per scope (`org`/`workspace`/`project`) with acknowledgements; durable conflicts; destructive-action confirmations that block and ask for a decision in interactive/unknown modes, while `auto`/`turbo` modes record them in a review queue.
- **Learning:** structured manual/automatic capture with secret redaction and 24-hour dedupe (duplicate capture returns the existing event with HTTP 200 and `deduplicated: true`), feedback, mistakes with a state lifecycle, and candidate lessons with review/retirement. Lesson proposals and task handoffs validate evidence as durable references (`memory:<key>`, `artifact:<ref>`, `file:<relative-path>`, `git:<sha>`, `test:<name>`); `memory:<key>` must resolve to an existing memory (within the project for handoffs and project-scoped lessons, or within the organization for workspace/org-scoped lessons), and local absolute or temporary paths are rejected (legacy evidence references remain accepted). Canonical memory is never rewritten silently: memory writes report `redacted`, and trusted documentation ingestion can opt out with `skip_redaction` (`corvo memories put --skip-redaction`; restricted to human `owner`/`admin`). Secret redaction recognizes real Corvo token lengths without redacting identifiers like `corvo_context`.
- **Audit and outbox:** hash-chained audit written in the same transaction as each mutation (project chains when a project is present, otherwise workspace/org chains), chain verification supporting legacy `corvo.audit.v1` and current `corvo.audit.v2` hashes, paginated event reads, durable outbox, and a cursor-based SSE stream (`/v1/outbox/stream`) fed by a shared per-organization outbox poller.
- **Operations:** `.dockerignore`, multi-stage `Dockerfile` with healthcheck, `docker-compose.yml`, health/readiness endpoints, automated and on-demand SurrealDB backup worker with retention and documented restore, in-memory HTTP rate limiting, authenticated Prometheus `/metrics`, `corvo doctor`, embedded migrations, and integration tests.

## Quickstart with Docker

Requirements: Docker and Docker Compose.

`docker-compose.yml` starts persistent SurrealDB 4.1.1 on the `corvo-data` volume (with a healthcheck) and `corvod` on `127.0.0.1:8080`, plus the persistent `corvo-backups` volume mounted at `/backups` for automated backups (`CORVO_BACKUP_DIR=/backups`, default interval `24h`, retention `7`). `corvod` waits for `surrealdb` with `condition: service_healthy`. Secrets are required and have no defaults.

```bash
# From the repository root; you may store these values in a local, untracked .env file.
export CORVO_SURREAL_PASSWORD="$(openssl rand -hex 24)"
export CORVO_BOOTSTRAP_TOKEN="$(openssl rand -hex 32)"

docker compose up -d
curl -sf http://127.0.0.1:8080/healthz
curl -sf http://127.0.0.1:8080/readyz
```

The compose service passes optional `CORVO_EMBEDDING_*` variables through to `corvod`; leave them empty to disable embeddings. The image healthcheck runs `corvo ready`.

Bootstrap the organization and human `owner` (single-use; creating the owner token; the plaintext token is shown only once):

```bash
curl -sS -X POST http://127.0.0.1:8080/v1/bootstrap \
  -H "Authorization: Bearer $CORVO_BOOTSTRAP_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"organization_name":"Corvo","owner_display_name":"Owner","owner_email":"owner@example.com"}'
```

Bootstrap succeeds only once, when no organization exists. If an organization already exists, `POST /v1/bootstrap` returns `409 conflict` and creates nothing.

Open the panel at `http://127.0.0.1:8080/` (redirects to `/app/`) and sign in with the `corvo_...` token returned by bootstrap.

## Local Development

Requirements: Go 1.27.5, SurrealDB 4.1.1, and Bun 1.4.5 for frontend work.

1. Start SurrealDB:

```bash
docker run -d --name corvo-surrealdb \
  -p 127.0.0.1:18000:8000 \
  -v corvo-data:/data \
  surrealdb/surrealdb:v4.1.1 start \
  --user root --pass '<password>' --bind 0.0.0.0:8000 \
  surrealkv:///data/corvo.db
```

2. (Optional) Rebuild the panel if you changed `web/`. Prebuilt assets live in `internal/webui/dist` and are embedded in the binary:

```bash
cd web
bun install --frozen-lockfile
bun run typecheck
bun run build
```

3. Build and run the server:

```bash
go build -o bin/corvod ./cmd/corvod
go build -o bin/corvo ./cmd/corvo
go build -o bin/corvo-mcp ./cmd/corvo-mcp

export CORVO_LISTEN_ADDR="127.0.0.1:8080"
export CORVO_SURREAL_URL="ws://127.0.0.1:18000"
export CORVO_SURREAL_USERNAME="root"
export CORVO_SURREAL_PASSWORD="<password>"
export CORVO_SURREAL_NAMESPACE="corvo"
export CORVO_SURREAL_DATABASE="corvo"
export CORVO_POOL_SIZE="8"
export CORVO_BOOTSTRAP_TOKEN="<token of at least 32 characters>"
# Optional automated backups; leave CORVO_BACKUP_DIR unset/empty to disable.
export CORVO_BACKUP_DIR="/var/lib/corvo/backups"
export CORVO_BACKUP_INTERVAL="24h"
export CORVO_BACKUP_RETENTION="7"
./bin/corvod
```

On startup, `corvod` connects to SurrealDB (retrying with backoff), applies pending embedded migrations (`0001`–`0012`), starts the memory indexer worker, and (when `CORVO_BACKUP_DIR` is set) starts the backup worker; if `CORVO_BACKUP_DIR` is empty, it logs an explicit `automated backups disabled` warning at startup. The server itself serves plain HTTP; bind it to loopback or place it behind a TLS-terminating reverse proxy when exposed beyond the host.

## Server Configuration

All variables are read at startup. Missing secrets fail fast, and secrets are never printed in logs.

| Variable | Required | Default | Description |
| :--- | :---: | :--- | :--- |
| `CORVO_LISTEN_ADDR` | No | `127.0.0.1:8080` | HTTP listen address. |
| `CORVO_SURREAL_URL` | Yes | — | SurrealDB `ws://` or `wss://` URL; `ws://` is accepted only for loopback hosts (non-loopback requires `wss://`). |
| `CORVO_SURREAL_USERNAME` | Yes | — | SurrealDB username. |
| `CORVO_SURREAL_PASSWORD` | Yes | — | SurrealDB password. |
| `CORVO_SURREAL_ALLOW_INSECURE_WS` | No | `false` | Explicit opt-in for non-loopback `ws://` on a trusted internal network (the bundled Compose network sets `true`). Accepts `true` or `false`. |
| `CORVO_SURREAL_NAMESPACE` | No | `corvo` | SurrealDB namespace. |
| `CORVO_SURREAL_DATABASE` | No | `corvo` | SurrealDB database. |
| `CORVO_POOL_SIZE` | No | `8` | Connection pool size (1–64). |
| `CORVO_BOOTSTRAP_TOKEN` | Yes | — | Secret for `POST /v1/bootstrap`; at least 32 characters, no leading/trailing whitespace, and not a degenerate repeated token. |
| `CORVO_RATE_LIMIT_RPS` | No | `500` | Per-client token refill rate in requests per second; must be a positive number (zero, negative, NaN, and infinite values fail startup). |
| `CORVO_RATE_LIMIT_BURST` | No | `2000` | Per-client token bucket burst capacity; must be a positive integer (zero, negative, and non-integer values fail startup). |
| `CORVO_EMBEDDING_PROVIDER` | No | `none` | `none` or `openai-compatible`. |
| `CORVO_EMBEDDING_BASE_URL` | With provider | — | Provider base `http://`/`https://` URL; `/embeddings` is used. `http://` is accepted only for loopback hosts; non-loopback requires `https://`. |
| `CORVO_EMBEDDING_MODEL` | With provider | — | Embedding model (1536 dimensions). |
| `CORVO_EMBEDDING_API_KEY` | With provider | — | Provider API key; required when the provider is not `none`. |
| `CORVO_BACKUP_DIR` | No | — (disabled) | Destination directory for automated backups. When empty, backups are disabled and `corvod` logs an explicit startup warning; `POST /v1/admin/backups` returns `503`. Directory is created/secured as `0700`. |
| `CORVO_BACKUP_INTERVAL` | No | `24h` | Go duration between scheduled backups; minimum `1m` (invalid, zero, negative, or shorter values fail startup). |
| `CORVO_BACKUP_RETENTION` | No | `7` | Integer >= 1: number of backups retained per prefix (oldest matching archives are deleted). |
| `CORVO_BACKUP_PREFIX` | No | `corvo` | Filename prefix for own backups; must start with a letter/digit and contain only letters, digits, `.`, `_`, or `-` (max 64 chars). |

When `CORVO_EMBEDDING_PROVIDER=none`, setting any of the other embedding variables is rejected.

## Backups and Restore

**Backup design.** When `CORVO_BACKUP_DIR` is set, `corvod` runs an initial backup immediately on startup and then one every `CORVO_BACKUP_INTERVAL`. Failures are logged and retried on the next interval without stopping the server. Each backup calls the real SurrealDB 4.1.1 HTTP API: `GET <http(s)://derived-surreal-url>/export` with HTTP Basic auth (`CORVO_SURREAL_USERNAME`/`CORVO_SURREAL_PASSWORD`) and the `surreal-ns` and `surreal-db` headers (the `ws://`/`wss://` URL is converted to `http://`/`https://`). SurrealDB 4.1.1 does **not** accept `?ns=...&db=...` query parameters on `/export`; headers are required. The response is the SurrealQL export stream (starting with `OPTION IMPORT;`, no `Content-Type` header, chunked transfer), including definitions and data.

Archives are written as `<prefix>-YYYYMMDDTHHMMSSZ.surql` (UTC; `-N` suffix if a same-second archive already exists) via a temporary file in the backup directory, mode `0600`, `fsync`, and atomic `rename`; the directory is mode `0700`. Retention removes only regular files matching the configured prefix and timestamp pattern, never foreign files. A manual synchronous backup can be triggered by an administrative human (`owner`/`admin`) via `POST /v1/admin/backups` or `corvo backup`; it records audit action `backup.created` and outbox event `backup.created` with filename/bytes/timestamp metadata. Disabled backups return `503 unavailable` explicitly. `corvod` shuts the backup worker down cleanly after HTTP drains and before closing the store.

**Security.** Backup archives contain the full database, including memory content, credentials hashes/token hashes, and audit data. Keep the directory `0700`, files `0600`, restrict volume access, encrypt disks/copies at rest, and ship copies to access-controlled offsite storage. Never commit backups or place them in world-readable directories. Logs never print SurrealDB credentials.

**Restore procedure (verified against SurrealDB 4.1.1).** Restoring is an operator action; Corvo does not expose an import endpoint. Use an isolated destination namespace/database when possible:

1. Quiesce writes and copy the archive out first:
   ```bash
   docker compose cp corvod:/backups/corvo-20261218T120000Z.surql ./restore.surql
   docker compose stop corvod
   chmod 600 ./restore.surql
   ```
   Do not point a running `corvod` at the destination while importing. If restoring over existing data, take a backup of the current state first and prefer a fresh/empty destination namespace/database.
2. Set connection variables from a host with HTTP access to SurrealDB (for the compose network, use `http://surrealdb:8000`; for a published local instance, `http://127.0.0.1:8000`):
   ```bash
   export SURREAL_HTTP="http://127.0.0.1:8000"
   export SURREAL_USER="root"
   export SURREAL_PASS="<password>"
   export TARGET_NS="corvo_restore_ns"
   export TARGET_DB="corvo_restore"
   ```
3. Create the isolated destination database (SurrealDB `/import` requires the namespace and database to already exist):
   ```bash
   curl -sS -u "$SURREAL_USER:$SURREAL_PASS" \
     -H 'Accept: application/json' \
     -H 'Content-Type: text/plain' \
     -X POST "$SURREAL_HTTP/sql" \
     --data-binary "DEFINE NAMESPACE $TARGET_NS; USE NS $TARGET_NS; DEFINE DATABASE $TARGET_DB;"
   ```
4. Import the archive with the `surreal-ns`/`surreal-db` headers. A successful import returns HTTP `200` with body `[]`; non-2xx or SQL error statements mean the restore failed:
   ```bash
   curl -sS -i -u "$SURREAL_USER:$SURREAL_PASS" \
     -H 'Accept: application/json' \
     -H "surreal-ns: $TARGET_NS" \
     -H "surreal-db: $TARGET_DB" \
     -H 'Content-Type: text/plain; charset=utf-8' \
     -X POST "$SURREAL_HTTP/import" \
     --data-binary @./restore.surql
   ```
5. Validate definitions and records directly with SQL before switching traffic:
   ```bash
   curl -sS -u "$SURREAL_USER:$SURREAL_PASS" \
     -H 'Accept: application/json' \
     -H "surreal-ns: $TARGET_NS" \
     -H "surreal-db: $TARGET_DB" \
     -H 'Content-Type: text/plain' \
     -X POST "$SURREAL_HTTP/sql" \
     --data-binary "INFO FOR DB; SELECT count() FROM audit_event GROUP ALL; SELECT * FROM organization LIMIT 1;"
   ```
   Confirm the expected tables, organization/owner row, and record counts (or query the business tables you rely on) are present.
6. Start `corvod` against the restored target (`CORVO_SURREAL_NAMESPACE`/`CORVO_SURREAL_DATABASE` set to `TARGET_NS`/`TARGET_DB`; in `docker-compose.yml` override those values or edit the service environment for an isolated restore, since the defaults are `corvo`/`corvo`). Startup applies embedded migrations idempotently. Verify `GET /readyz` and a representative authenticated API read before retiring the old database. Delete `./restore.surql` copies when no longer needed and retain the original archive per policy. API tokens use the `corvo_` prefix followed by unpadded URL-safe base64 of at least 32 random bytes generated with `crypto/rand`; only a SHA-256 hash and a short display hint are stored.

CLI variables: `CORVO_URL` (default `http://127.0.0.1:8080`), `CORVO_TOKEN` for authenticated commands, and `CORVO_BOOTSTRAP_TOKEN` only for `corvo bootstrap`.

## Observability

`GET /metrics` exposes Prometheus text format (`text/plain; version=0.0.4; charset=utf-8`) and requires a valid API Bearer token; missing or invalid credentials return `401 unauthenticated`. Scrape example:

```bash
curl -sS http://127.0.0.1:8080/metrics \
  -H "Authorization: Bearer $CORVO_TOKEN"
```

The endpoint includes `corvo_http_requests_total` counters labeled by normalized `method`, `route` (ServeMux pattern or a controlled `rate_limited`/`unmatched` label, never raw path IDs), and `status`; `corvo_http_request_duration_seconds` histograms per method/route with fixed buckets; `corvo_rate_limit_rejections_total`; `corvo_outbox_sse_subscribers_active` and `corvo_outbox_sse_subscribers_limit`; backup metrics `corvo_backup_enabled`, `corvo_backup_last_success_timestamp_seconds`, `corvo_backup_last_attempt_timestamp_seconds`, `corvo_backup_last_size_bytes`, and the counter `corvo_backup_runs_total{result="success|failure"}`; and runtime gauges (`corvo_runtime_goroutines`, `corvo_runtime_heap_alloc_bytes`, `corvo_runtime_heap_sys_bytes`, `corvo_runtime_heap_objects`).

HTTP rate limiting uses an in-memory token bucket keyed by the SHA-256 hash of a syntactically valid Bearer token; when no Bearer token is present, a non-empty `corvo_session` cookie is hashed as the key so SPA sessions do not share one bucket by IP, falling back to the remote address host otherwise. `X-Forwarded-For` is not trusted. `/healthz`, `/readyz`, and `OPTIONS` requests are exempt. Exceeding the limit returns `429` with the standard JSON error envelope (`code: "rate_limited"`, `retryable: true`), a `Retry-After` header, and increments the rejection counter. State is per process and resets on restart; it is not shared across multiple `corvod` replicas. Inactive buckets are swept periodically and the bucket map is capped to bound memory.

## CLI, MCP, and Panel

### CLI

```bash
export CORVO_URL="http://127.0.0.1:8080"
export CORVO_TOKEN="corvo_..."

corvo doctor
corvo health
corvo ready
corvo backup
corvo me
corvo workspaces create --name "Engineering"
corvo workspaces list --limit 50
corvo projects create --workspace <wsp_id> --name "My project" --description "..."
corvo projects list --workspace <wsp_id>
corvo init --workspace "Engineering" --name "My project" --description "..."
corvo projects current --id-only
corvo principals create --kind agent --name "Builder" --provider anthropic --model claude-x \
  --execution-mode auto --reasoning-effort high --metadata '{"team":"platform"}'
corvo principals list --limit 50
corvo tokens issue --principal <prn_id> --label laptop --scope project:<prj_id>:read
corvo tokens update --token-id <tok_id> --scope project:<prj_id>:write
corvo tokens update --token-id <tok_id> --clear
corvo tokens list
corvo workflow set --project <prj_id> --file workflow.json
corvo tasks create --project <prj_id> --title "Implement X" --priority 2
corvo tasks claim --project <prj_id> --task <tsk_id> --lease-ttl-seconds 60
corvo tasks renew --project <prj_id> --task <tsk_id> --lease <lse_id> --ttl-seconds 120
corvo tasks handoff --project <prj_id> --task <tsk_id> --lease <lse_id> \
  --outcome PASS --summary "done" --evidence "tests passed" --complete --to-status done
corvo confirmations pending --project <prj_id> --limit 50
corvo lessons proposed --project <prj_id> --limit 50
corvo context-bundle --project <prj_id> --query "auth architecture" --budget-tokens 1200 --response-format compact
corvo docs sync --project <prj_id> --root /path/to/repo --json
corvo docs sync --project <prj_id> --root /path/to/repo --apply --json
corvo setup opencode --url http://127.0.0.1:8080 --token "$CORVO_TOKEN" --project <prj_id>
corvo audit verify --project <prj_id>
corvo outbox list --after-sequence 0 --limit 50
```

`corvo backup` triggers an immediate synchronous backup via `POST /v1/admin/backups` using `CORVO_TOKEN` (must belong to a human `owner`/`admin`), prints `filename`, `bytes`, and `timestamp` as JSON, and exits non-zero with the server error if backups are disabled (`503`). `corvo --help` lists every command: `doctor`, `health`, `ready`, `backup`, `bootstrap`, `me`, `code status|warm`, `init`, `workspaces` (`create|list`), `projects` (`create|list|current`), `principals` (`create|list`), `tokens` (`issue|update|revoke|list`), `memories` (`put|get|list|history|archive|restore|index`), `docs sync`, `setup opencode`, `graph` (`link|traverse|unlink`), `search`, `context`, `context-bundle`, `audit` (`list|verify`), `outbox list`, `workflow` (`set|get`), `tasks` (`create|list|get|claim|renew|transition|handoff`), `time` (`add|start|stop`), `stats`, `instructions` (`create|update|effective|ack`), `conflicts` (`open|resolve|list`), `confirmations` (`request|decide|review|queue|pending`), `captures` (`record|list`), `feedback record`, `mistakes` (`record|status`), and `lessons` (`propose|review|active|retire|proposed`). List commands for memories, tasks, captures, lessons, conflicts, confirmations and identity accept `--limit` and `--offset` and return pagination metadata (`limit`, `offset`, `truncated`, `next_offset`). `search` accepts `--include-content` to return full chunk text; `context-bundle` accepts `--response-format full|compact`. `docs sync` supports `--root DIR`, `--apply`, and `--json`. `setup opencode` supports `--url`, `--token`, `--project`, `--home DIR`, `--skip-mcp`, and `--dry-run`. Lease renewal and handoffs are `tasks` subcommands (`tasks claim`, `tasks renew`, `tasks handoff`), not top-level commands.

Project resolution precedence: an explicit `--project` flag, then `CORVO_PROJECT_ID` in the environment, then the nearest `.corvo/project.json` within the current repository (walking up from the working directory only to the closest `.git` root; without a `.git` root only the current directory is inspected), and finally `CORVO_PROJECT_ID` from `~/.config/corvo/opencode.env` only outside any git repository. Inside a git repository without a binding the global fallback is ignored (the project stays unset) to prevent crossing projects. A malformed, symlinked, oversized (>64 KiB), or invalid binding fails closed instead of falling back to an ancestor or global value. `corvo init` validates/creates the workspace and project, writes `.corvo/project.json` at the repository root, seeds the default `todo`/`in_progress`/`done` workflow when absent, and syncs documentation; existing bindings are validated against the API and reject conflicting `--workspace`/`--name`/`--description` flags. `corvo_task_create` also seeds that default workflow for existing projects that have none, and `corvo_workflow_get`/`corvo_workflow_set` manage workflows over MCP. Tokens accept repeatable `--scope TYPE:ID:ACCESS` (`workspace|project`, `read|write`) and `tokens update` replaces scopes or clears them with `--clear` (sending an explicit `[]`); `{}` or `null` bodies are rejected. `corvo tokens` and other commands that call plain list endpoints follow pagination metadata (`truncated`/`next_offset`) automatically.

`principals create --kind agent` accepts the full `agentmeta.AgentParameters` set: `--provider` and `--model` (required), plus `--model-version`, `--reasoning-mode`, `--reasoning-effort`, `--temperature` (`[0,2]`), `--top-p` (`(0,1]`), `--harness`, `--harness-version`, `--client-version`, `--prompt-template-id`, `--session-id`, `--run-id`, `--execution-mode`, and `--metadata` (JSON object of string values). Agent-only flags are rejected for `--kind human`.

### MCP

`corvo-mcp` speaks JSON-RPC 2.0 over stdio against the same HTTP API. It is configured with `CORVO_URL` and `CORVO_TOKEN` in the process environment and exposes intent-oriented tools:

`corvo_code_status`, `corvo_code_symbols`, `corvo_code_find_symbol`, `corvo_code_references`, `corvo_code_definition`, `corvo_code_hover`, `corvo_code_diagnostics`, `corvo_context`, `corvo_search`, `corvo_memory_get`, `corvo_memory_store`, `corvo_workflow_get`, `corvo_workflow_set`, `corvo_task_list`, `corvo_task_create`, `corvo_task_claim`, `corvo_task_renew`, `corvo_task_transition`, `corvo_task_handoff`, `corvo_capture`, `corvo_feedback`, `corvo_mistake`, `corvo_mistake_status`, `corvo_lesson_propose`, `corvo_instructions_effective`, `corvo_lessons_active`, `corvo_confirmation_request`. The initialize response includes project memory/learning instructions plus the resolved `project_id` so MCP hosts (including OpenCode) surface the context-first and automatic-capture protocol. `integrations/opencode/` ships the OpenCode V2 server plugin (`ctx.location` and `session.compaction.ended` events only; automatic captures for completed task handoffs, failed mutating/shell tools, and compaction summaries), a `corvo` skill, and the MCP launcher wrapper. `corvo_search` defaults to snippets; pass `include_content` for full text. `corvo_context` accepts `response_format: "full" | "compact"` (default `full`). `corvo setup opencode` installs the plugin, skill, and wrapper under `~/.config/opencode`, writes `~/.config/corvo/opencode.env` with mode `0600`, and merges the Corvo MCP server into `~/.config/opencode/opencode.jsonc` without overwriting unrelated settings. `opencode.env` may also define `CORVO_AGENT_TOKEN`: when present, the MCP wrapper and plugin prefer it over `CORVO_TOKEN` for agent MCP/hook calls, while the CLI keeps using `CORVO_TOKEN` (for example an owner-scoped token for admin commands). When `CORVO_PROJECT_ID` is present, the MCP server advertises that default in `initialize`, makes `project_id` optional in the schemas of project-scoped tools, and injects it when omitted (including optional-project tools when no explicit `workspace_id` is supplied; explicit workspace scopes keep workspace/org-wide semantics); JSON `null` is treated as omitted. The shell wrapper, CLI, plugin, and MCP launcher share the same `.corvo/project.json` resolution and `opencode.env` parsing rules (`KEY=VALUE`, CRLF and surrounding whitespace trimmed, values may contain `=`; no `export` prefix), with the global fallback restricted to non-repository directories.

Tool schemas match the API: `corvo_memory_store` accepts the canonical `forced` boolean (the legacy `force` alias is still accepted, but the two cannot be combined; omitted force is never injected), accepts `skip_redaction` (enforced server-side for human `owner`/`admin` actors), and `corvo_task_claim` advertises `lease_ttl_seconds` with default `60` and range `1..86400` and always sends the positive value explicitly in the API request body. Link `to_kind` values are restricted to the typed anchor kinds; lesson evidence must use durable references as described above.

Example MCP client configuration:

```json
{
  "mcpServers": {
    "corvo": {
      "command": "/path/to/corvo-mcp",
      "env": {
        "CORVO_URL": "http://127.0.0.1:8080",
        "CORVO_TOKEN": "corvo_..."
      }
    }
  }
}
```

### Web Panel

The embedded Vue SPA is served at `/app/`. `GET /app` without the trailing slash redirects with `307` to `/app/`; legacy entry points `GET /`, `/panel`, and `/login` redirect with `302` to `/app/`. It includes:

- Cookie-based SPA sessions. `POST /v1/session` validates a `corvo_...` API token and sets `corvo_session` as an `HttpOnly`, `SameSite=Strict`, `Path=/` cookie (with `Secure` when the request is served over direct TLS; `Max-Age` capped at 7 days or the token expiry, whichever is sooner) plus a non-`HttpOnly` `corvo_csrf` double-submit cookie. The plaintext token is never persisted in browser storage or returned in the JSON response; the frontend keeps the CSRF token in memory only. `GET /v1/session` restores the session after reload, and mutating cookie-authenticated requests require the matching `X-CSRF-Token` header (with `SameSite=Strict` and same-origin `Sec-Fetch-Site`/`Origin` checks as defense in depth). Logout calls `DELETE /v1/session`, which revokes the token server-side (self-revoke is allowed for its owner) and expires both cookies; if revocation fails the UI warns while still clearing local state and cookies are cleared server-side. API, CLI, and MCP clients continue to authenticate with `Authorization: Bearer` and are unaffected by the SPA CSRF requirement.
- CSP and `Cache-Control: no-store` on the HTML shell (hashed assets under `/app/assets/` are immutable and long-lived).
- Top bar with workspace selector, navigation, global `⌘K` search, and profile menu.
- Sidebar with project tree and counts; filters, expandable subtasks, drag-and-drop task ordering/status moves, inline subtask creators, colored status icons and tag chips, and two List groupings: by workflow status (collapsible status groups with WIP counts and per-group quick add) or by subtasks (`Parent tasks`, `Standalone tasks`, and `Subtasks of hidden parents`). The Board view has one column per workflow status in workflow order with task counts, WIP badges, per-card subtask badges/counts, inline quick add, and drag-and-drop transitions with lease fencing.
- Task detail drawer with interactive title/description, status, assignee, dates, priority, time estimate, sprint points, tags, tracking and subtasks; comments and activity feed; and a Technical tab for claim/lease, handoffs, time entries, and timers. A separate tag manager maintains per-project tag names and colors, seeded with a recommended starter set.
- Functional Home/Dashboard with actionable KPIs, workload by status, assignee charts, overdue/due-this-week table, completed-this-week, and latest activity/comment feed; Memory (manifest, search, history, archive/restore/index), Agents (agent creation with declared parameters and tokens), Queues (conflicts, pending confirmations, review queue, proposed/active lessons), Audit (events, chain verification, outbox), and Settings views. Memory and Queues list views show truncation state and a "Load more" control driven by the paginated API responses.

## Tests

Integration tests use a real SurrealDB server with `root`/`root` at `CORVO_TEST_SURREAL_URL` (default `ws://127.0.0.1:18000`) and a unique database per test; they skip only when the server is unreachable.

```bash
# Full suite (with a test SurrealDB running root/root)
CORVO_TEST_SURREAL_URL=ws://127.0.0.1:18000 go test -race -count=1 ./...

# Frontend unit tests (Bun's built-in runner, no extra dependencies)
cd web && bun test

# Lint/unit and frontend checks
go vet ./...
cd web && bun run typecheck && bun run build
```

`.github/workflows/ci.yml` runs the same checks on push and pull requests: Go formatting/vet/tests against an ephemeral SurrealDB `v4.1.1`, plus frontend typecheck/tests/build and the OpenCode plugin test.

## Releases

Pushing a semantic version tag (for example `git tag v0.1.0 && git push origin v0.1.0`) runs `.github/workflows/release.yml`:

- Rebuilds the embedded web panel and compiles `corvo`, `corvod`, and `corvo-mcp` for `linux`, `darwin` (macOS), and `windows` on `amd64` and `arm64`.
- Publishes GitHub Release archives `corvo_<version>_<os>_<arch>.tar.gz` (`zip` on Windows) containing the three binaries, `README.md`, and `LICENSE`, plus a combined `SHA256SUMS` file and generated release notes.
- Builds and pushes multi-arch `linux/amd64` and `linux/arm64` images to `ghcr.io/ivangsm/corvo`, tagged with the release version, `<major>.<minor>`, `<major>`, and `latest`.

The workflow uses `GITHUB_TOKEN` with `contents: write` and `packages: write`; a newly created GHCR package may need its visibility configured in GitHub package settings.

## Repository Structure

```text
.github/workflows/ CI (push/PR) and Release (semver tags) workflows
cmd/
  corvod/           HTTP server, worker, and embedded SPA
  corvo/            CLI
  corvo-mcp/        stdio MCP server
internal/
  agentmeta/        declared AgentParameters, provenance classes, validation/normalization
  api/              /v1 routes, auth, errors, list validation, outbox SSE + per-org hub
  apperr/           standardized application error codes and helpers
  auth/             token cryptography (crypto/rand, SHA-256 hashing, display hints)
  httpapi/          HTTP foundation, request IDs, recovery, envelopes, health/readiness
  config/           fail-fast environment configuration
  store/            SurrealDB pool, transactions, and embedded migrations (0001–0016)
  events/           hash-chained audit (v1/v2) + transactional outbox
  identity/         organizations, workspaces, projects, principals, tokens, RBAC
  id/               prefixed opaque identifier generation
  memory/           OCC memory, revisions, typed-anchor links, evidence graph
  retrieval/        chunking, FTS/vector/RRF, context packs, index removal
  embeddings/       OpenAI-compatible HTTP client
  redact/           shared secret redaction helpers
  backup/           SurrealDB HTTP export worker, atomic archives, retention, restore integration tests
  worker/           durable per-organization cursor memory indexer
  work/             workflows, tasks, claims/leases, handoffs, time, stats
  instructions/     prioritized versioned instructions
  governance/       conflicts and destructive-action confirmations
  learning/         redacted capture, feedback, mistakes, lesson candidates
  evidence/         durable evidence reference validation (`memory:<key>`, etc.)
  docssync/         Markdown/MDC discovery, key mapping, drift detection, apply
  contextpack/      budgeted context bundle composer (full/compact)
  client/           HTTP client used by CLI and MCP
  cli/              CLI commands, agent parameter flags, setup, and doctor
  mcp/              stdio JSON-RPC MCP protocol
  webui/            embedded SPA handler and assets
integrations/
  opencode/         embedded plugin, skill, wrapper, and CLI setup assets
web/                Vue 3 + TypeScript + Vite + Tailwind CSS SPA (Bun)
Dockerfile          multi-stage build (Bun 1.4.5 + Go 1.27.5 + distroless runtime)
docker-compose.yml  persistent SurrealDB (healthcheck) + corvod
LICENSE             Apache License 2.0
```

## Operational Notes

- `corvo doctor` checks `health`, `ready`, and `auth` (when `CORVO_TOKEN` is set) and prints JSON; exit codes: `0` healthy, `1` failure, `2` usage/configuration error.
- `GET /healthz` is liveness only; `GET /readyz` pings the configured store with a bounded timeout (2s default) and fails closed with `503` if no pinger is configured or the ping fails.
- Secrets have no defaults; do not commit `.env` files or tokens to the repository. Bootstrap is single-use and fails with `409 conflict` once an organization exists.
- The context bundle defaults to a 1000-token budget and scales the default memory-snippet cap with the remaining budget (~1 snippet per 50 estimated tokens, capped at 50); an explicit `max_memory_snippets` overrides it. It approximates tokens at ~4 runes/token, greedily packs instructions first, then lessons, then memory citations, and reports `used_tokens`, `budget_tokens`, omitted counts split by budget vs snippet limit, `truncated`, `degraded`, `warnings`, and `payload_tokens_estimate` (estimated tokens of the serialized response excluding that field itself); `used_tokens` never exceeds the budget. Citations contain only budgeted snippets (no duplicated full text). A blank query skips memory retrieval. `response_format: "compact"` omits storage-only citation/instruction/lesson fields and reports smaller payloads while preserving the same budget and omission counts.
- `corvo docs sync` is read-only unless `--apply` is passed. Key mapping is compatible with the existing corpus (`docs/...`, `rules/...`, `serena/...`, `egm/...`, `root/...`), excludes noise directories/worktrees and `TODO.md`, and deduplicates identical content deterministically (preferring non-`hf-security`, `CLAUDE.md`, then path order). `stale_or_missing` is informational only: sync never archives or deletes. `--apply` uses OCC (`expected_parent_hash`) and `skip_redaction: true`, so the token must belong to a human `owner`/`admin`.
- Evidence validation for lesson proposals and handoffs requires durable references and rejects local absolute/temporary file paths; `memory:<key>` must resolve to an existing memory in the project scope (handoffs and project-scoped lessons) or anywhere in the organization for workspace/org-scoped lessons. `file:<relative-path>` remains relative and is not checked on the server filesystem.
- Entity list endpoints accept an optional `limit` query parameter from 1 to 200 (default 200); audit and outbox pages default to 50 and cap at 200. List query parsing rejects unknown parameters and repeated values with `400 invalid_argument`.
- Capture dedupe is scoped by organization/project and a rolling 24-hour window after redaction; a duplicate returns the existing event with HTTP `200` and `deduplicated: true` instead of creating a new row. Creating a capture returns `201`.
- Archiving a memory purges its search index synchronously in the API handler (an index purge error fails the request); restoring reindexes synchronously best-effort, with the `memory.restored` outbox event as the worker retry path.
- Audit events written now use `corvo.audit.v2`, which includes `previous_hash` in the hash preimage; verification still accepts legacy `corvo.audit.v1` rows. Instruction acknowledgements are versioned.
- Organization transactions (`Store.OrgTx`) combine a per-`Store` in-process lock with a per-organization SurrealDB lease row (`org_tx_lock`, migration 0011) held across the interactive transaction and released after commit, rollback, or cancellation; abandoned leases expire via a 15-second server-side TTL (`time::now()`), including after a crash. Services wrap domain, audit, and outbox writes in `OrgTx`, keeping `outbox_event.sequence` contiguous per organization and `audit_event.chain_seq` contiguous and hash-chained across multiple `corvod` replicas sharing a SurrealDB database. A transaction that outlives the 15-second lease may overlap with another writer; SurrealDB OCC and unique indexes reject the collision and the existing bounded retry loops handle it, so the lease reduces contention but is not the correctness backstop. Direct `Store.Tx` callers bypass the lease and rely on OCC retries.
- Outbox streaming uses a shared per-organization poller over the durable outbox (default 500ms) that wakes SSE subscribers; it does not use SurrealDB `LIVE SELECT` notifications. It supports `after_sequence`/`Last-Event-ID`, emits heartbeats, revalidates token/principal state and token scopes (closing with a non-retryable `forbidden` error frame when a stream no longer satisfies the token's current scopes), enforces a per-organization subscriber limit (256), and exits cleanly on shutdown or token expiry.
- The embedded Vue SPA exchanges its API token for an `HttpOnly`, `SameSite=Strict` session cookie and a double-submit CSRF cookie; the token is never persisted in browser storage. Cookie-authenticated mutations require `X-CSRF-Token`, and logout revokes the session token on the server and expires both cookies. Restarting `corvod` preserves valid API tokens until explicitly revoked or expired; API/CLI/MCP clients keep using `Authorization: Bearer`.
- TLS is required for non-loopback SurrealDB (`wss://`) and embedding (`https://`) endpoints. The HTTP daemon itself does not terminate TLS.
- Not implemented today: a distributed tracing exporter, offsite/encrypted backup replication (configure storage-backed offsite copies of the backup volume your policy requires), and automated restore orchestration. Treat the SurrealDB data volume, external reverse proxy, host-level snapshots, and restore drills as operator responsibilities.
- Automated SurrealDB backups are implemented by the `corvod` backup worker and documented in [Backups and Restore](#backups-and-restore); keeping `CORVO_BACKUP_DIR` empty logs an explicit startup warning and disables the feature.

## License

Copyright 2026 Iván Salazar. Corvo is licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
