import { afterEach, beforeEach, expect, test } from "bun:test"
import { mkdtempSync, mkdirSync, writeFileSync } from "node:fs"
import { join } from "node:path"
import { tmpdir } from "node:os"

process.env.CORVO_OPENCODE_ENV = "/nonexistent/corvo-opencode-test.env"
const plugin = (await import("./index.ts")).default

type Hook = (event: any) => Promise<void> | void
type CapturedCall = { url: string; init: any }

function makeCtx(options: Record<string, unknown> = {}) {
  const sessionHooks = new Map<string, Hook>()
  const toolHooks = new Map<string, Hook>()
  const ctx = {
    options,
    session: {
      hook: async (name: string, fn: Hook) => {
        sessionHooks.set(name, fn)
        return { dispose: async () => {} }
      },
    },
    tool: {
      hook: async (name: string, fn: Hook) => {
        toolHooks.set(name, fn)
        return { dispose: async () => {} }
      },
    },
  }
  return { ctx, sessionHooks, toolHooks }
}

const originalFetch = globalThis.fetch
let calls: CapturedCall[] = []

beforeEach(() => {
  process.env.CORVO_URL = "http://corvo.test"
  process.env.CORVO_TOKEN = "test-token-secret"
  process.env.CORVO_PROJECT_ID = "prj_test"
  delete process.env.CORVO_AUTO_LEARNING
  delete process.env.CORVO_CAPTURE_TOOL_ERRORS
  delete process.env.CORVO_CAPTURE_HANDOFFS
  calls = []
  globalThis.fetch = (async (input: any, init: any) => {
    calls.push({ url: String(input), init })
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    })
  }) as any
})

afterEach(() => {
  globalThis.fetch = originalFetch
})

test("compaction hook captures session_summary when result.summary exists", async () => {
  const { ctx, sessionHooks } = makeCtx()
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")
  expect(compaction).toBeDefined()

  await compaction!({ sessionID: "ses_1", result: { summary: "Compacted summary text" } })

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_test/captures")
  expect(calls[0].init.headers.Authorization).toBe("Bearer test-token-secret")
  const body = JSON.parse(calls[0].init.body)
  expect(body.source).toBe("hook")
  expect(body.kind).toBe("session_summary")
  expect(body.summary).toBe("Compacted summary text")
  expect(body.content).toContain("Compacted summary text")
  expect(body.content).toContain("session_id: ses_1")
  expect(body.metadata.session_id).toBe("ses_1")
  expect(body.metadata.trigger).toBe("compaction")
})

test("compaction hook does not invent a summary and stays fail-open", async () => {
  const { ctx, sessionHooks } = makeCtx()
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")

  await compaction!({ sessionID: "ses_2", result: {} })
  await compaction!({ sessionID: "ses_2", result: { summary: "   " } })
  expect(calls.length).toBe(0)

  globalThis.fetch = (async () => {
    throw new Error("offline")
  }) as any
  await compaction!({ sessionID: "ses_2", result: { summary: "still safe" } })
})

test("compaction summary capture truncates very long summaries", async () => {
  const { ctx, sessionHooks } = makeCtx()
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")
  const longSummary = "x".repeat(700)

  await compaction!({ sessionID: "ses_3", result: { summary: longSummary } })

  expect(calls.length).toBe(1)
  const body = JSON.parse(calls[0].init.body)
  expect(body.summary.length).toBe(500)
  expect(body.summary.endsWith("…")).toBe(true)
  expect(body.content.length).toBeLessThanOrEqual(18000)
})

test("captureHandoffs defaults to true and captures completed task handoffs", async () => {
  const { ctx, toolHooks } = makeCtx()
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")

  await after!({
    sessionID: "ses_4",
    id: "call_1",
    tool: "corvo_task_handoff",
    status: "completed",
    input: {
      project_id: "prj_override",
      task_id: "tsk_1",
      outcome: "PASS",
      summary: "done",
      evidence: ["tests passed"],
    },
  })

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_override/captures")
  const body = JSON.parse(calls[0].init.body)
  expect(body.source).toBe("hook")
  expect(body.kind).toBe("task_handoff")
  expect(body.metadata.task_id).toBe("tsk_1")
})

test("captureHandoffs false disables task handoff captures", async () => {
  const { ctx, toolHooks } = makeCtx({ captureHandoffs: false })
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")

  await after!({
    sessionID: "ses_5",
    id: "call_2",
    tool: "corvo_task_handoff",
    status: "completed",
    input: {
      task_id: "tsk_2",
      outcome: "PASS",
      summary: "done",
      evidence: ["tests passed"],
    },
  })

  expect(calls.length).toBe(0)
})

test("plugin auto-detects project from .corvo/project.json in the repository", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-repo-"))
  mkdirSync(join(repo, ".git"))
  mkdirSync(join(repo, ".corvo"))
  writeFileSync(join(repo, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_repo_binding" }))
  const nested = join(repo, "apps", "web")
  mkdirSync(nested, { recursive: true })

  delete process.env.CORVO_PROJECT_ID
  const { ctx, sessionHooks } = makeCtx()
  ctx.directory = nested
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")

  await compaction!({ sessionID: "ses_repo", result: { summary: "Repo-bound summary" } })

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_repo_binding/captures")
})

test("failed tool captures remain enabled by default", async () => {
  const { ctx, toolHooks } = makeCtx()
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")

  await after!({
    sessionID: "ses_6",
    id: "call_3",
    tool: "bash",
    status: "error",
    input: { command: "go test ./..." },
    error: { message: "exit status 1" },
  })

  expect(calls.length).toBe(1)
  const body = JSON.parse(calls[0].init.body)
  expect(body.kind).toBe("tool_error")
  expect(body.content).toContain("exit status 1")
})

test("prefixed corvo read-only, codeintel, and transient edit errors are not captured", async () => {
  const { ctx, toolHooks } = makeCtx()
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")

  for (const tool of [
    "corvo_corvo_context",
    "corvo_corvo_code_symbols",
    "mcp__corvo__corvo_code_diagnostics",
    "edit",
    "edit_file",
    "write",
  ]) {
    await after!({
      sessionID: "ses_skip",
      id: `call_${tool}`,
      tool,
      status: "error",
      input: { path: "foo.ts" },
      error: { message: "transient or read-only error" },
    })
  }

  expect(calls.length).toBe(0)
})

test("plugin auto-detect ignores parent binding outside the repository boundary", async () => {
  const parent = mkdtempSync(join(tmpdir(), "corvo-plugin-parent-"))
  mkdirSync(join(parent, ".corvo"))
  writeFileSync(join(parent, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_parent" }))
  const child = join(parent, "unversioned")
  mkdirSync(child)

  delete process.env.CORVO_PROJECT_ID
  const { ctx, sessionHooks } = makeCtx()
  ctx.directory = child
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")

  await compaction!({ sessionID: "ses_boundary", result: { summary: "No binding here" } })

  expect(calls.length).toBe(0)
})

test("plugin fails closed on malformed or symlinked project bindings", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-invalid-"))
  mkdirSync(join(repo, ".corvo"))
  writeFileSync(join(repo, ".corvo", "project.json"), `{"project_id":`)
  delete process.env.CORVO_PROJECT_ID
  const { ctx } = makeCtx()
  ctx.directory = repo
  await expect(plugin.setup(ctx)).rejects.toThrow(/invalid JSON/)

  const symlinkRepo = mkdtempSync(join(tmpdir(), "corvo-plugin-symlink-"))
  const target = join(mkdtempSync(join(tmpdir(), "corvo-plugin-target-")), "project.json")
  writeFileSync(target, JSON.stringify({ project_id: "prj_target" }))
  mkdirSync(join(symlinkRepo, ".corvo"))
  const { symlinkSync } = await import("node:fs")
  symlinkSync(target, join(symlinkRepo, ".corvo", "project.json"))
  const { ctx: ctx2 } = makeCtx()
  ctx2.directory = symlinkRepo
  await expect(plugin.setup(ctx2)).rejects.toThrow(/symlink/)
})

test("plugin compaction resolves the event repository binding", async () => {
  const repoA = mkdtempSync(join(tmpdir(), "corvo-plugin-repo-a-"))
  const repoB = mkdtempSync(join(tmpdir(), "corvo-plugin-repo-b-"))
  mkdirSync(join(repoA, ".corvo"))
  mkdirSync(join(repoB, ".corvo"))
  writeFileSync(join(repoA, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_a" }))
  writeFileSync(join(repoB, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_b" }))

  delete process.env.CORVO_PROJECT_ID
  const { ctx, sessionHooks } = makeCtx()
  ctx.directory = repoA
  await plugin.setup(ctx)
  const compaction = sessionHooks.get("compaction")

  await compaction!({
    sessionID: "ses_multi",
    directory: repoB,
    result: { summary: "Summary from repo B" },
  })

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_b/captures")
})

test("plugin server resolves project binding from the supplied context cwd", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-server-"))
  mkdirSync(join(repo, ".corvo"))
  writeFileSync(join(repo, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_server" }))
  mkdirSync(join(repo, ".git"))

  delete process.env.CORVO_PROJECT_ID
  const hooks = await plugin.server({ directory: repo })
  await hooks["tool.execute.after"](
    { sessionID: "ses_server", id: "call_server", tool: "bash", status: "error", input: { command: "false" }, error: { message: "failed" } },
    {},
    "failed",
    "error",
  )

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_server/captures")
})
