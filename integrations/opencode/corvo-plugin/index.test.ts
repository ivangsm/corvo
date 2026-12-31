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
  const eventQueue: any[] = []
  let eventSignal: AbortSignal | undefined
  let wake: (() => void) | undefined
  const ctx = {
    options,
    location: { directory: process.cwd() },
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
    event: {
      subscribe: (subscribeOptions: { signal?: AbortSignal } = {}) => {
        eventSignal = subscribeOptions.signal
        return {
          async *[Symbol.asyncIterator]() {
            for (;;) {
              if (eventSignal?.aborted) return
              if (eventQueue.length > 0) {
                yield eventQueue.shift()
                continue
              }
              await new Promise<void>((resolve) => {
                wake = resolve
                eventSignal?.addEventListener("abort", () => resolve(), { once: true })
              })
            }
          },
        }
      },
    },
  }
  const emitEvent = async (event: any) => {
    eventQueue.push(event)
    const pending = wake
    wake = undefined
    pending?.()
    await new Promise((resolve) => setTimeout(resolve, 5))
  }
  return { ctx, sessionHooks, toolHooks, emitEvent }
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

test("compaction event captures session_summary from session.compaction.ended", async () => {
  const { ctx, emitEvent } = makeCtx()
  await plugin.setup(ctx)
  await emitEvent({
    id: "evt_compaction_1",
    type: "session.compaction.ended",
    created: 1,
    data: { sessionID: "ses_1", reason: "auto", text: "Compacted summary text" },
  })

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
  expect(body.metadata.trigger).toBe("session.compaction.ended")
})

test("compaction event ignores other events and blank summaries and stays fail-open", async () => {
  const { ctx, emitEvent } = makeCtx()
  await plugin.setup(ctx)

  await emitEvent({ id: "evt_1", type: "session.compaction.started", data: { sessionID: "ses_2", reason: "auto" } })
  await emitEvent({ id: "evt_2", type: "session.compaction.ended", data: { sessionID: "ses_2", text: "   " } })
  await emitEvent({ id: "evt_3", type: "session.compaction.ended", data: { sessionID: "ses_2" } })
  expect(calls.length).toBe(0)

  globalThis.fetch = (async () => {
    throw new Error("offline")
  }) as any
  await emitEvent({ id: "evt_4", type: "session.compaction.ended", data: { sessionID: "ses_2", text: "still safe" } })
})

test("compaction summary capture truncates very long summaries", async () => {
  const { ctx, emitEvent } = makeCtx()
  await plugin.setup(ctx)
  const longSummary = "x".repeat(700)

  await emitEvent({ id: "evt_long", type: "session.compaction.ended", data: { sessionID: "ses_3", text: longSummary } })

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
  const { ctx, emitEvent } = makeCtx()
  ctx.location = { directory: nested }
  await plugin.setup(ctx)

  await emitEvent({ id: "evt_repo", type: "session.compaction.ended", data: { sessionID: "ses_repo", text: "Repo-bound summary" } })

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
  const { ctx, emitEvent } = makeCtx()
  ctx.location = { directory: child }
  await plugin.setup(ctx)

  await emitEvent({ id: "evt_boundary", type: "session.compaction.ended", data: { sessionID: "ses_boundary", text: "No binding here" } })

  expect(calls.length).toBe(0)
})

test("plugin fails closed on malformed or symlinked project bindings", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-invalid-"))
  mkdirSync(join(repo, ".git"))
  mkdirSync(join(repo, ".corvo"))
  writeFileSync(join(repo, ".corvo", "project.json"), `{"project_id":`)
  delete process.env.CORVO_PROJECT_ID
  const { ctx } = makeCtx()
  ctx.location = { directory: repo }
  await expect(plugin.setup(ctx)).rejects.toThrow(/invalid JSON/)

  const symlinkRepo = mkdtempSync(join(tmpdir(), "corvo-plugin-symlink-"))
  mkdirSync(join(symlinkRepo, ".git"))
  const target = join(mkdtempSync(join(tmpdir(), "corvo-plugin-target-")), "project.json")
  writeFileSync(target, JSON.stringify({ project_id: "prj_target" }))
  mkdirSync(join(symlinkRepo, ".corvo"))
  const { symlinkSync } = await import("node:fs")
  symlinkSync(target, join(symlinkRepo, ".corvo", "project.json"))
  const { ctx: ctx2 } = makeCtx()
  ctx2.location = { directory: symlinkRepo }
  await expect(plugin.setup(ctx2)).rejects.toThrow(/symlink/)
})

test("plugin compaction event resolves the event location repository binding", async () => {
  const repoA = mkdtempSync(join(tmpdir(), "corvo-plugin-repo-a-"))
  const repoB = mkdtempSync(join(tmpdir(), "corvo-plugin-repo-b-"))
  mkdirSync(join(repoA, ".git"))
  mkdirSync(join(repoB, ".git"))
  mkdirSync(join(repoA, ".corvo"))
  mkdirSync(join(repoB, ".corvo"))
  writeFileSync(join(repoA, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_a" }))
  writeFileSync(join(repoB, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_b" }))

  delete process.env.CORVO_PROJECT_ID
  const { ctx, emitEvent } = makeCtx()
  ctx.location = { directory: repoA }
  await plugin.setup(ctx)

  await emitEvent({
    id: "evt_multi",
    type: "session.compaction.ended",
    location: { directory: repoB },
    data: { sessionID: "ses_multi", text: "Summary from repo B" },
  })

  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_b/captures")
})

test("plugin resolves project and injects hint from OpenCode V2 ctx.location", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-v2-location-"))
  mkdirSync(join(repo, ".git"))
  mkdirSync(join(repo, ".corvo"))
  writeFileSync(join(repo, ".corvo", "project.json"), JSON.stringify({ project_id: "prj_v2_location" }))

  delete process.env.CORVO_PROJECT_ID
  const { ctx, sessionHooks, toolHooks } = makeCtx()
  ctx.location = { directory: repo, project: { directory: repo, canonical: repo } }
  await plugin.setup(ctx as any)

  const contextEvent: any = { system: [] }
  await sessionHooks.get("context")!(contextEvent)
  expect(contextEvent.system[0].text).toContain("project_id=prj_v2_location")
  expect(contextEvent.system[0].text).toContain("Pass project_id=prj_v2_location")
  expect(contextEvent.system[0].text).toContain("default to it")

  const after = toolHooks.get("execute.after")
  await after!({
    sessionID: "ses_v2",
    id: "call_v2",
    tool: "shell",
    status: "error",
    input: { command: "exit 1" },
    error: { message: "v2 shell failure" },
  })
  expect(calls.length).toBe(1)
  expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_v2_location/captures")
  const body = JSON.parse(calls[0].init.body)
  expect(body.kind).toBe("tool_error")
  expect(body.content).toContain("v2 shell failure")
})

test("plugin captures OpenCode V2 session.compaction.ended events", async () => {
  const { ctx, emitEvent } = makeCtx()
  await plugin.setup(ctx)
  await emitEvent({
    id: "evt_compaction",
    type: "session.compaction.ended",
    created: 1,
    location: { directory: "/tmp/unused" },
    data: { sessionID: "ses_compaction_v2", reason: "auto", text: "Compacted V2 summary" },
  })
  expect(calls.length).toBe(1)
  const body = JSON.parse(calls[0].init.body)
  expect(body.kind).toBe("session_summary")
  expect(body.summary).toBe("Compacted V2 summary")
  expect(body.content).toContain("session_id: ses_compaction_v2")
  expect(body.metadata.trigger).toBe("session.compaction.ended")
})

test("plugin ignores opencode.env project fallback inside a repository without a binding", async () => {
  const repo = mkdtempSync(join(tmpdir(), "corvo-plugin-v2-unbound-"))
  mkdirSync(join(repo, ".git"))
  const envFile = join(mkdtempSync(join(tmpdir(), "corvo-plugin-env-")), "opencode.env")
  writeFileSync(envFile, "CORVO_PROJECT_ID=prj_global_fallback\n")
  const previousEnvFile = process.env.CORVO_OPENCODE_ENV
  process.env.CORVO_OPENCODE_ENV = envFile
  delete process.env.CORVO_PROJECT_ID
  try {
    const { ctx, sessionHooks, toolHooks } = makeCtx()
    ctx.location = { directory: repo }
    await plugin.setup(ctx as any)
    const contextEvent: any = { system: [] }
    await sessionHooks.get("context")!(contextEvent)
    expect(contextEvent.system[0].text).toContain("no Corvo project is bound")
    await toolHooks.get("execute.after")!({
      sessionID: "ses_unbound",
      id: "call_unbound",
      tool: "shell",
      status: "error",
      input: { command: "false" },
      error: { message: "should not capture" },
    })
    expect(calls.length).toBe(0)
  } finally {
    process.env.CORVO_OPENCODE_ENV = previousEnvFile
  }
})

test("plugin captures OpenCode V2 shell completed with nonzero exit metadata", async () => {
  const { ctx, toolHooks } = makeCtx()
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")
  await after!({
    sessionID: "ses_shell_nonzero",
    id: "call_shell_nonzero",
    tool: "shell",
    status: "completed",
    input: { command: "sh -c 'exit 7'" },
    result: {
      content: [
        { type: "text", text: "(no output)" },
        { type: "text", text: "Exit code: 7" },
      ],
      metadata: { status: "completed", truncated: false, exit: 7 },
    },
  })
  expect(calls.length).toBe(1)
  const body = JSON.parse(calls[0].init.body)
  expect(body.kind).toBe("tool_error")
  expect(body.summary).toBe("Tool failure: shell")
  expect(body.content).toContain("exit code 7")
})

test("plugin does not capture successful shell completion", async () => {
  const { ctx, toolHooks } = makeCtx()
  await plugin.setup(ctx)
  const after = toolHooks.get("execute.after")
  await after!({
    sessionID: "ses_shell_ok",
    id: "call_shell_ok",
    tool: "shell",
    status: "completed",
    input: { command: "echo ok" },
    result: { content: [{ type: "text", text: "ok" }], metadata: { status: "completed", truncated: false, exit: 0 } },
  })
  expect(calls.length).toBe(0)
})

test("plugin uses opencode.env project fallback outside any git repository", async () => {
  const dir = mkdtempSync(join(tmpdir(), "corvo-plugin-outside-git-"))
  const envFile = join(mkdtempSync(join(tmpdir(), "corvo-plugin-env-outside-")), "opencode.env")
  writeFileSync(envFile, "CORVO_PROJECT_ID=prj_outside_fallback\n")
  const previousEnvFile = process.env.CORVO_OPENCODE_ENV
  process.env.CORVO_OPENCODE_ENV = envFile
  delete process.env.CORVO_PROJECT_ID
  try {
    const { ctx, toolHooks } = makeCtx()
    ctx.location = { directory: dir }
    await plugin.setup(ctx as any)
    await toolHooks.get("execute.after")!({
      sessionID: "ses_outside",
      id: "call_outside",
      tool: "shell",
      status: "error",
      input: { command: "false" },
      error: { message: "outside git failure" },
    })
    expect(calls.length).toBe(1)
    expect(calls[0].url).toBe("http://corvo.test/v1/projects/prj_outside_fallback/captures")
  } finally {
    process.env.CORVO_OPENCODE_ENV = previousEnvFile
  }
})
