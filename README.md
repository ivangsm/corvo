# Corvo

**Corvo** is a central server for teams of humans and agents that unifies auditable memory, work coordination, and human supervision under one identity, provenance, and audit model.

- **Engine:** Go 1.27 and SurrealDB 4.1.1 (documents, graph, FTS, vectors, transactions, and notifications in one engine).
- **Interfaces:** HTTP API `/v1`, `corvo` CLI, `corvo-mcp` stdio MCP server, and web panel at `/app/`.
- **Panel:** Vue 3 + TypeScript + Vite + Tailwind CSS 4, built only with Bun.

## Features

- **Identity and tenancy:** organizations, workspaces, projects, human and agent principals, agent profiles with model/provider/execution mode, revocable Bearer tokens, and roles as metadata. Corvo authenticates and records provenance; tool permissions for agents remain with the LLM/harness.
- **Versioned memory:** strict OCC with `expected_parent_hash`, stale-revision diff, hash-chained history, archive/restore, provenance, and evidence-backed links.
- **Knowledge graph:** typed anchors (`memory`, `task`, `handoff`, `file`, `symbol`, `service`, `artifact`) and edges with relation, evidence, source, and active state; traversal by direction, depth, and relation filters.
- **Retrieval:** deterministic chunking, BM25 FTS search, HNSW vector search (1536 dimensions), weighted RRF hybrid search, lexical fallback, and context packs with token budgets and citations.
- **Embeddings and auto-indexing:** configurable OpenAI-compatible client and a durable worker that indexes memory stores/restores and removes archived memory from the index, using per-organization cursors.
- **Work and workflows:** versioned per-project workflow with states, transitions, WIP limits, and immutable versions; tasks/subtasks, priorities, assignees, due dates, claims with leases/fencing, renewal, reclaim, transitions, and handoffs with evidence.
- **Time and statistics:** manual entries, timers with ownership, and derived project metrics (status, priority, active/stuck leases, tracked time, handoffs, transitions, average cycle time).
- **Instructions and governance:** prioritized, versioned instructions per scope (`org`/`workspace`/`project`) with acknowledgements; durable conflicts; destructive-action confirmations that block and ask for a decision in interactive/unknown modes, while `auto`/`turbo` modes record them in a review queue.
- **Learning:** structured manual/automatic capture with secret redaction and dedupe, feedback, mistakes with a state lifecycle, and candidate lessons with review/retirement. Canonical memory is never rewritten silently.
- **Audit and outbox:** per-project hash-chained audit written in the same transaction as each mutation, chain verification, paginated event reads, durable outbox, and cursor-based SSE stream (`/v1/outbox/stream`).
- **Operations:** `.dockerignore`, multi-stage `Dockerfile`, `docker-compose.yml`, health/readiness endpoints, `corvo doctor`, and integration smoke tests.

## Quickstart with Docker

Requirements: Docker and Docker Compose.

`docker-compose.yml` starts persistent SurrealDB 4.1.1 on the `corvo-data` volume and `corvod` on `127.0.0.1:8080`. Secrets are required and have no defaults.

```bash
# From the repository root; you may store these values in a local, untracked .env file.
export CORVO_SURREAL_PASSWORD="$(openssl rand -hex 24)"
export CORVO_BOOTSTRAP_TOKEN="$(openssl rand -hex 32)"

docker compose up -d --build
curl -sf http://127.0.0.1:8080/healthz
curl -sf http://127.0.0.1:8080/readyz
```

Bootstrap an organization and owner (can also provision additional organizations when `CORVO_BOOTSTRAP_TOKEN` is presented; the resulting token is shown only once):

```bash
curl -sS -X POST http://127.0.0.1:8080/v1/bootstrap \
  -H "Authorization: Bearer $CORVO_BOOTSTRAP_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"organization_name":"Corvo","owner_display_name":"Owner","owner_email":"owner@example.com"}'
```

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
./bin/corvod
```

On startup, `corvod` applies pending migrations and starts the memory indexer worker.

## Server Configuration

All variables are read at startup. Missing secrets fail fast, and secrets are never printed in logs.

| Variable | Required | Default | Description |
| :--- | :---: | :--- | :--- |
| `CORVO_LISTEN_ADDR` | No | `127.0.0.1:8080` | HTTP listen address. |
| `CORVO_SURREAL_URL` | Yes | — | SurrealDB `ws://` or `wss://` URL. |
| `CORVO_SURREAL_USERNAME` | Yes | — | SurrealDB username. |
| `CORVO_SURREAL_PASSWORD` | Yes | — | SurrealDB password. |
| `CORVO_SURREAL_NAMESPACE` | No | `corvo` | SurrealDB namespace. |
| `CORVO_SURREAL_DATABASE` | No | `corvo` | SurrealDB database. |
| `CORVO_POOL_SIZE` | No | `8` | Connection pool size (1–64). |
| `CORVO_BOOTSTRAP_TOKEN` | Yes | — | Secret for `POST /v1/bootstrap` (minimum 32 characters). |
| `CORVO_EMBEDDING_PROVIDER` | No | `none` | `none` or `openai-compatible`. |
| `CORVO_EMBEDDING_BASE_URL` | With provider | — | Provider base `http://`/`https://` URL; `/embeddings` is used. |
| `CORVO_EMBEDDING_MODEL` | With provider | — | Embedding model (1536 dimensions). |
| `CORVO_EMBEDDING_API_KEY` | With provider | — | Provider API key; required when the provider is not `none`. |

CLI variables: `CORVO_URL` (default `http://127.0.0.1:8080`), `CORVO_TOKEN` for authenticated commands, and `CORVO_BOOTSTRAP_TOKEN` only for `corvo bootstrap`.

## CLI, MCP, and Panel

### CLI

```bash
export CORVO_URL="http://127.0.0.1:8080"
export CORVO_TOKEN="corvo_..."

corvo doctor
corvo me
corvo projects create --workspace <wsp_id> --name "My project" --description "..."
corvo workflow set --project <prj_id> --file workflow.json
corvo tasks create --project <prj_id> --title "Implement X" --priority 2
corvo context-bundle --project <prj_id> --query "auth architecture" --budget-tokens 1200
corvo audit verify --project <prj_id>
corvo outbox list --after-sequence 0 --limit 50
```

`corvo --help` lists every command: identity, memory/graph, search/context, workflow/tasks/leases/handoffs/time/stats, instructions, conflicts/confirmations, captures/feedback/mistakes/lessons, audit, and outbox.

### MCP

`corvo-mcp` speaks JSON-RPC 2.0 over stdio against the same HTTP API. It is configured with `CORVO_URL` and `CORVO_TOKEN` in the process environment and exposes intent-oriented tools:

`corvo_context`, `corvo_search`, `corvo_memory_get`, `corvo_memory_store`, `corvo_task_list`, `corvo_task_create`, `corvo_task_claim`, `corvo_task_transition`, `corvo_task_handoff`, `corvo_capture`, `corvo_feedback`, `corvo_mistake`, `corvo_instructions_effective`, `corvo_lessons_active`, `corvo_confirmation_request`.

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

The SPA is served at `/app/` (and `/`, `/login`, `/panel` redirect to `/app/`). It includes:

- Token login (stored in browser `localStorage` and sent via `Authorization: Bearer`) and logout.
- Top bar with workspace selector, navigation, global `⌘K` search, and profile menu.
- Sidebar with project tree and counts; List and Board views grouped by status or subtasks, filters, expandable subtasks, and drag-and-drop transitions with fencing.
- Task detail drawer with claim, lease renewal, transition, handoff, subtasks, time entries, and timers.
- Functional Home/Dashboard, Memory (manifest, search, history, archive/restore/index), Agents (agent creation and tokens), Queues (conflicts, pending confirmations, review queue, proposed/active lessons), Audit (events, chain verification, outbox), and Settings views.

## Tests

Integration tests use a real SurrealDB server with `root`/`root` at `CORVO_TEST_SURREAL_URL` (default `ws://127.0.0.1:18000`) and a unique database per test; they skip only when the server is unreachable.

```bash
# Full suite (with a test SurrealDB running root/root)
CORVO_TEST_SURREAL_URL=ws://127.0.0.1:18000 go test -race -count=1 ./...

# Lint/unit and frontend checks
go vet ./...
cd web && bun run typecheck && bun run build
```

## Repository Structure

```text
cmd/
  corvod/           HTTP server, worker, and embedded SPA
  corvo/            CLI
  corvo-mcp/        stdio MCP server
internal/
  api/              /v1 routes, auth, errors, outbox SSE
  httpapi/          HTTP foundation, request IDs, recovery, envelopes
  config/           fail-fast environment configuration
  store/            SurrealDB pool, transactions, and embedded migrations
  events/           hash-chained audit + transactional outbox
  identity/         organizations, workspaces, projects, principals, tokens
  memory/           OCC memory, revisions, links, evidence graph
  retrieval/        chunking, FTS/vector/RRF, context packs, index removal
  embeddings/       OpenAI-compatible HTTP client
  worker/           durable per-organization cursor memory indexer
  work/             workflows, tasks, claims/leases, handoffs, time, stats
  instructions/     prioritized versioned instructions
  governance/       conflicts and destructive-action confirmations
  learning/         redacted capture, feedback, mistakes, lesson candidates
  contextpack/      budgeted context bundle composer
  auditview/        audit/outbox reads for the panel
  client/           HTTP client used by CLI and MCP
  cli/              CLI commands and doctor
  mcp/              stdio JSON-RPC MCP protocol
  webui/            embedded SPA handler and assets
  web/              legacy server-rendered panel
web/                Vue 3 + TypeScript + Vite + Tailwind CSS SPA (Bun)
Dockerfile          multi-stage build (Bun + Go + distroless runtime)
docker-compose.yml  persistent SurrealDB + corvod
```

## Operational Notes

- `corvo doctor` checks `health`, `ready`, and `auth` (when `CORVO_TOKEN` is set) and prints JSON; exit codes: `0` healthy, `1` failure, `2` usage/configuration error.
- Secrets have no defaults; do not commit `.env` files or tokens to the repository.
- The embedded Vue SPA stores its Bearer token in browser `localStorage`; restarting `corvod` preserves valid API tokens until explicitly revoked or expired (use Log out in the panel to clear browser state).
- The outbox SSE stream (`GET /v1/outbox/stream`) is durable by sequence and supports `after_sequence`/`Last-Event-ID`.

## License

Copyright 2026 Iván Salazar. Corvo is licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
