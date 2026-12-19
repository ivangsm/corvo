/**
 * Corvo OpenCode adapter (V1 + V2).
 *
 * Connects OpenCode lifecycle/tool hooks to the Corvo HTTP API for automatic
 * learning capture while agents work. Explicit context/search/task/learning
 * operations are exposed through the Corvo MCP server; this plugin supplies
 * the automatic safety net:
 *   - successful corvo task handoffs become structured captures;
 *   - failed mutating/shell tools become captures for later review;
 *   - compaction summaries become session captures when available.
 *
 * It is fail-open: a missing token, unreachable server, or HTTP error never
 * blocks or crashes the host. Secrets are redacted server-side and never logged.
 */

import { readFileSync } from "node:fs"
import { homedir } from "node:os"
import { resolve } from "node:path"

type PluginOptions = {
  projectId?: string
  url?: string
  autoLearning?: boolean
  captureToolErrors?: boolean
  captureHandoffs?: boolean
}

type RuntimeConfig = {
  url: string
  token: string
  projectId: string
  autoLearning: boolean
  captureToolErrors: boolean
  captureHandoffs: boolean
}

const ENV_FILE = process.env.CORVO_OPENCODE_ENV || resolve(homedir(), ".config/corvo/opencode.env")
const READ_ONLY_TOOLS = new Set([
  "read", "glob", "grep", "list", "codesearch", "webfetch", "websearch", "todowrite",
  "corvo_context", "corvo_search", "corvo_memory_get", "corvo_instructions_effective",
  "corvo_lessons_active", "corvo_task_list",
])

function readEnvFile(): Record<string, string> {
  try {
    const contents = readFileSync(ENV_FILE, "utf8")
    const out: Record<string, string> = {}
    for (const line of contents.split(/\r?\n/)) {
      const trimmed = line.trim()
      if (!trimmed || trimmed.startsWith("#")) continue
      const idx = trimmed.indexOf("=")
      if (idx <= 0) continue
      out[trimmed.slice(0, idx).trim()] = trimmed.slice(idx + 1).trim()
    }
    return out
  } catch {
    return {}
  }
}

function resolveRuntime(options: PluginOptions = {}): RuntimeConfig {
  const file = readEnvFile()
  const env = process.env
  return {
    url: (options.url || env.CORVO_URL || file.CORVO_URL || "http://127.0.0.1:8080").replace(/\/+$/, ""),
    token: env.CORVO_TOKEN || file.CORVO_TOKEN || "",
    projectId: options.projectId || env.CORVO_PROJECT_ID || file.CORVO_PROJECT_ID || "",
    autoLearning: options.autoLearning !== false && env.CORVO_AUTO_LEARNING !== "false",
    captureToolErrors: options.captureToolErrors !== false && env.CORVO_CAPTURE_TOOL_ERRORS !== "false",
    captureHandoffs: options.captureHandoffs !== false && env.CORVO_CAPTURE_HANDOFFS !== "false",
  }
}

const warned = new Set<string>()
const callInputs = new Map<string, Record<string, unknown>>()

function warnOnce(key: string, message: string) {
  if (warned.has(key)) return
  warned.add(key)
  console.error(`[corvo] ${message}`)
}

function normalizeToolName(tool: string): string {
  const lower = tool.toLowerCase()
  const last = lower.split(/[.:/]/).pop() || lower
  return last
}

async function capture(config: RuntimeConfig, projectId: string, body: Record<string, unknown>) {
  if (!config.autoLearning) return
  if (!config.token) {
    warnOnce("token", "auto-learning disabled: CORVO_TOKEN is not configured")
    return
  }
  if (!projectId) {
    warnOnce("project", "auto-learning skipped: no Corvo project_id available")
    return
  }
  try {
    const res = await fetch(`${config.url}/v1/projects/${encodeURIComponent(projectId)}/captures`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${config.token}`,
      },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(4000),
    })
    if (!res.ok) {
      warnOnce(`http:${res.status}`, `auto-capture returned HTTP ${res.status}`)
    }
  } catch {
    warnOnce("transport", "auto-capture failed: Corvo endpoint unreachable")
  }
}

function truncate(value: unknown, max: number): string {
  const text = typeof value === "string" ? value : value === undefined || value === null ? "" : JSON.stringify(value)
  const normalized = text.replace(/\u0000/g, "").trim()
  return normalized.length <= max ? normalized : `${normalized.slice(0, max - 1)}…`
}

function parseJsonFromToolResult(value: unknown): Record<string, unknown> | undefined {
  if (!value) return undefined
  if (typeof value === "object") {
    const obj = value as Record<string, unknown>
    if (typeof obj.text === "string") return parseJsonFromToolResult(obj.text)
    if (typeof obj.content === "string") return parseJsonFromToolResult(obj.content)
    if (Array.isArray(obj.content)) {
      const textPart = obj.content.find((part: any) => part?.type === "text" && typeof part.text === "string")?.text
      if (textPart) return parseJsonFromToolResult(textPart)
    }
    if (typeof obj.output === "string") return parseJsonFromToolResult(obj.output)
    return obj
  }
  if (typeof value === "string") {
    const trimmed = value.trim()
    if (!trimmed.startsWith("{") && !trimmed.startsWith("[")) return undefined
    try {
      const parsed = JSON.parse(trimmed)
      return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : undefined
    } catch {
      return undefined
    }
  }
  return undefined
}

function projectIdFor(input: Record<string, unknown> | undefined, config: RuntimeConfig): string {
  if (input && typeof input.project_id === "string" && input.project_id.trim()) return input.project_id.trim()
  return config.projectId
}

async function handleCompletedTool(
  config: RuntimeConfig,
  toolRaw: string,
  input: Record<string, unknown>,
  result: unknown,
  sessionID: string,
) {
  const tool = normalizeToolName(toolRaw)
  if (!tool.includes("task_handoff")) return
  if (!config.captureHandoffs) return
  const parsed = parseJsonFromToolResult(result)
  const projectId = projectIdFor(input, config)
  const taskID = typeof input.task_id === "string" ? input.task_id : typeof parsed?.task_id === "string" ? parsed.task_id : ""
  const outcome = typeof input.outcome === "string" ? input.outcome : typeof parsed?.outcome === "string" ? parsed.outcome : "unknown"
  const summary = typeof input.summary === "string" ? input.summary : typeof parsed?.summary === "string" ? parsed.summary : ""
  if (!projectId || !taskID) return
  const evidence = Array.isArray(input.evidence) ? input.evidence : Array.isArray(parsed?.evidence) ? parsed.evidence : []
  const content = [
    `Automatic capture of completed task handoff (${tool}).`,
    `task_id: ${taskID}`,
    `outcome: ${outcome}`,
    `summary: ${summary}`,
    `evidence: ${Array.isArray(evidence) ? evidence.join(", ") : String(evidence)}`,
    parsed ? `handoff_result: ${JSON.stringify(parsed).slice(0, 3000)}` : "",
  ].filter(Boolean).join("\n")
  await capture(config, projectId, {
    source: "hook",
    kind: "task_handoff",
    summary: truncate(`Task handoff ${outcome}: ${summary || taskID}`, 500),
    content: truncate(content, 18000),
    metadata: {
      automatic: true,
      trigger: "tool.execute.after",
      tool,
      task_id: taskID,
      outcome,
      session_id: sessionID,
    },
  })
}

async function handleFailedTool(
  config: RuntimeConfig,
  toolRaw: string,
  input: Record<string, unknown>,
  errorText: string,
  sessionID: string,
) {
  if (!config.captureToolErrors) return
  const tool = normalizeToolName(toolRaw)
  if (READ_ONLY_TOOLS.has(tool) || tool.startsWith("corvo_task_")) return
  const projectId = projectIdFor(input, config)
  if (!projectId) return
  const content = [
    `Automatic capture of failed tool execution.`,
    `tool: ${toolRaw}`,
    `error: ${truncate(errorText, 6000)}`,
    `input: ${truncate(input, 6000)}`,
  ].join("\n")
  await capture(config, projectId, {
    source: "hook",
    kind: "tool_error",
    summary: truncate(`Tool failure: ${tool}`, 500),
    content: truncate(content, 18000),
    metadata: {
      automatic: true,
      trigger: "tool.execute.after",
      tool: toolRaw,
      session_id: sessionID,
    },
  })
}

async function handleCompaction(config: RuntimeConfig, event: any) {
  const summary = typeof event?.result?.summary === "string" ? event.result.summary.trim() : ""
  if (!summary) return
  const sessionID = String(
    event?.sessionID ??
      event?.sessionId ??
      event?.session_id ??
      event?.session?.id ??
      event?.result?.sessionID ??
      event?.result?.session_id ??
      "",
  )
  const content = [
    summary,
    sessionID ? `session_id: ${sessionID}` : "",
  ].filter(Boolean).join("\n\n")
  await capture(config, config.projectId, {
    source: "hook",
    kind: "session_summary",
    summary: truncate(summary, 500),
    content: truncate(content, 18000),
    metadata: {
      automatic: true,
      trigger: "compaction",
      session_id: sessionID,
    },
  })
}

function toolResultText(result: unknown): string {
  if (typeof result === "string") return result
  if (!result || typeof result !== "object") return ""
  const obj = result as Record<string, unknown>
  if (typeof obj.content === "string") return obj.content
  if (Array.isArray(obj.content)) {
    return obj.content
      .filter((part: any) => part?.type === "text" && typeof part.text === "string")
      .map((part: any) => part.text)
      .join("\n")
  }
  if (typeof obj.output === "string") return obj.output
  return ""
}

function rememberInput(sessionID: string, callID: string, input: Record<string, unknown>) {
  if (callID) callInputs.set(`${sessionID}:${callID}`, input)
  if (callInputs.size > 500) {
    const first = callInputs.keys().next().value
    if (first) callInputs.delete(first)
  }
}

function takeInput(sessionID: string, callID: string, fallback: unknown): Record<string, unknown> {
  const stored = callInputs.get(`${sessionID}:${callID}`)
  if (callID) callInputs.delete(`${sessionID}:${callID}`)
  if (stored) return stored
  return fallback && typeof fallback === "object" ? fallback as Record<string, unknown> : {}
}

function sharedHooks(config: RuntimeConfig) {
  return {
    "tool.execute.before": async (input: any, output: any) => {
      if (!input || !output || typeof output !== "object") return
      const args = output.args && typeof output.args === "object" ? output.args : {}
      rememberInput(String(input.sessionID ?? ""), String(input.callID ?? ""), args)
    },
    "tool.execute.after": async (input: any, output: any, errorText?: string, status?: string) => {
      const sessionID = String(input?.sessionID ?? "")
      const callID = String(input?.callID ?? input?.id ?? "")
      const args = takeInput(sessionID, callID, input?.args ?? input?.input)
      if (status === "error" || errorText) {
        await handleFailedTool(config, String(input?.tool ?? ""), args, errorText || toolResultText(output), sessionID)
        return
      }
      await handleCompletedTool(config, String(input?.tool ?? ""), args, output, sessionID)
    },
    "experimental.chat.system.transform": async (_input: any, output: any) => {
      const hint = config.projectId
        ? `Corvo MCP is active for project_id=${config.projectId}. Follow the Corvo memory/learning protocol and use corvo_context before acting.`
        : "Corvo MCP is active. Follow the Corvo memory/learning protocol and pass the project_id explicitly to Corvo tools."
      if (Array.isArray(output?.system)) {
        if (output.system.length > 0 && typeof output.system[output.system.length - 1] === "string") {
          output.system[output.system.length - 1] += `\n\n${hint}`
        } else {
          output.system.push(hint)
        }
      }
    },
  }
}

export default {
  id: "corvo",
  async setup(ctx: any) {
    const config = resolveRuntime((ctx?.options ?? {}) as PluginOptions)
    const hooks = sharedHooks(config)
    const registrations: Array<{ dispose: () => Promise<void> }> = []

    if (ctx?.session?.hook) {
      registrations.push(await ctx.session.hook("context", async (event: any) => {
        const hint = config.projectId
          ? `Corvo MCP is active for project_id=${config.projectId}. Follow the Corvo memory/learning protocol and use corvo_context before acting.`
          : "Corvo MCP is active. Follow the Corvo memory/learning protocol and pass the project_id explicitly to Corvo tools."
        if (Array.isArray(event?.system)) {
          event.system.push({ type: "text", text: hint })
        }
      }))
      registrations.push(await ctx.session.hook("compaction", async (event: any) => {
        try {
          await handleCompaction(config, event)
        } catch {}
      }))
    }
    if (ctx?.tool?.hook) {
      registrations.push(await ctx.tool.hook("execute.before", async (call: any) => {
        const args = call?.input && typeof call.input === "object" ? call.input : {}
        rememberInput(String(call?.sessionID ?? ""), String(call?.id ?? ""), args)
      }))
      registrations.push(await ctx.tool.hook("execute.after", async (call: any) => {
        const sessionID = String(call?.sessionID ?? "")
        const callID = String(call?.id ?? "")
        const args = call?.input && typeof call.input === "object" ? call.input as Record<string, unknown> : takeInput(sessionID, callID, {})
        if (callID) callInputs.delete(`${sessionID}:${callID}`)
        if (call?.status === "error") {
          await handleFailedTool(config, String(call?.tool ?? ""), args, truncate(call?.error?.message ?? call?.error ?? "", 6000), sessionID)
        } else if (call?.status === "completed") {
          await handleCompletedTool(config, String(call?.tool ?? ""), args, call?.result, sessionID)
        }
      }))
    }
    return async () => {
      for (const registration of registrations) {
        try { await registration.dispose() } catch {}
      }
    }
  },
  async server() {
    const config = resolveRuntime()
    return sharedHooks(config)
  },
}
