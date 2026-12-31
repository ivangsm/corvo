import type { StateDef, Task, Workflow, WorkflowDefinition } from './types'

export const DEFAULT_WORKFLOW_NAME = 'Default Workflow'

export function defaultWorkflowDefinition(): WorkflowDefinition {
  return {
    initial_state: 'todo',
    states: [{ name: 'todo' }, { name: 'in_progress' }, { name: 'in_review' }, { name: 'done' }],
    transitions: [
      { from: 'todo', to: 'in_progress' },
      { from: 'in_progress', to: 'in_review' },
      { from: 'in_review', to: 'done' },
      { from: 'in_progress', to: 'todo' },
      { from: 'in_review', to: 'in_progress' },
    ],
  }
}

export function defaultWorkflowPayload() {
  return { name: DEFAULT_WORKFLOW_NAME, definition: defaultWorkflowDefinition() }
}

export function initials(name: string | null | undefined): string {
  const clean = (name ?? '').trim()
  if (!clean) return '?'
  const parts = clean.split(/\s+/).filter(Boolean)
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase()
  return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase()
}

const AVATAR_COLORS = [
  '#6c5ce7',
  '#0f9b8e',
  '#d97706',
  '#e05a7a',
  '#2f8fd8',
  '#8b5cf6',
  '#2f9e6e',
  '#c2410c',
  '#0891b2',
  '#be3ea6',
  '#4f6ef7',
  '#b45309',
]

export function hashString(input: string): number {
  let hash = 0
  for (let i = 0; i < input.length; i++) {
    hash = (hash * 31 + input.charCodeAt(i)) >>> 0
  }
  return hash
}

export function avatarColor(seed: string | null | undefined): string {
  const value = seed ?? ''
  return AVATAR_COLORS[hashString(value) % AVATAR_COLORS.length]
}

export function avatarStyle(seed: string | null | undefined): Record<string, string> {
  return { backgroundColor: avatarColor(seed) }
}

const PROJECT_COLORS = ['#7b68ee', '#2f9e6e', '#d97706', '#2f8fd8', '#e05a7a', '#0891b2', '#8b5cf6', '#c2410c']

export function projectColor(seed: string | null | undefined): string {
  return PROJECT_COLORS[hashString(seed ?? '') % PROJECT_COLORS.length]
}

export interface StatusStyle {
  name: string
  label: string
  color: string
  bg: string
  border: string
}

export type StatusProgressKind = 'dashed' | 'pie' | 'check' | 'cancelled'

export interface StatusProgress {
  kind: StatusProgressKind
  /** Percentage of the pie fill for kind === 'pie'. */
  percent: number
}

export function statusProgress(status: string): StatusProgress {
  const key = (status ?? '').trim().toLowerCase().replace(/[_-]+/g, ' ').replace(/\s+/g, ' ')
  if (!key) return { kind: 'dashed', percent: 0 }
  if (key.includes('cancel')) return { kind: 'cancelled', percent: 0 }
  if (
    key === 'backlog' ||
    key === 'open' ||
    key === 'todo' ||
    key === 'to do' ||
    key.includes('backlog') ||
    key.includes('not started')
  ) {
    return { kind: 'dashed', percent: 0 }
  }
  if (key.includes('done') || key.includes('ship') || key.includes('complete') || key.includes('closed')) {
    return { kind: 'check', percent: 100 }
  }
  if (key.includes('deploy') || key.includes('release')) return { kind: 'pie', percent: 90 }
  if (key.includes('test') || key.includes('qa') || key.includes('verify')) return { kind: 'pie', percent: 82 }
  if (key.includes('review')) return { kind: 'pie', percent: 70 }
  if (key.includes('progress') || key.includes('doing') || key.includes('development') || key.includes('dev')) {
    return { kind: 'pie', percent: 50 }
  }
  if (key.includes('design')) return { kind: 'pie', percent: 35 }
  if (key.includes('scop') || key.includes('plan') || key.includes('triage') || key.includes('refine')) {
    return { kind: 'pie', percent: 22 }
  }
  if (key.includes('block') || key.includes('hold')) return { kind: 'pie', percent: 50 }
  return { kind: 'pie', percent: 35 }
}

/**
 * Explains what each workflow state means in the project, in Spanish, so
 * status chips can show a tooltip with the purpose of the state.
 */
export function statusDescription(status: string): string {
  const key = (status ?? '').trim().toLowerCase().replace(/[_-]+/g, ' ').replace(/\s+/g, ' ')
  if (!key) return 'Sin estado asignado.'
  if (key.includes('cancel')) return 'Trabajo descartado; no se va a implementar ni continuar.'
  if (key === 'backlog' || key === 'open' || key === 'todo' || key === 'to do' || key.includes('backlog') || key.includes('not started')) {
    return 'Ideas y pendientes sin priorizar ni definir alcance; todavía no se planea trabajarlos.'
  }
  if (key.includes('done') || key.includes('ship') || key.includes('complete') || key.includes('closed')) {
    return 'Trabajo terminado, desplegado o entregado en producción.'
  }
  if (key.includes('deploy') || key.includes('release')) return 'El cambio está listo para desplegarse o publicarse en producción.'
  if (key.includes('test') || key.includes('qa') || key.includes('verify')) {
    return 'El cambio está en validación de QA o pruebas antes de liberarse.'
  }
  if (key.includes('review')) return 'El cambio está terminado y espera revisión de código, MR o aprobación.'
  if (key.includes('progress') || key.includes('doing') || key.includes('development') || key.includes('dev')) {
    return 'El equipo está implementando el cambio.'
  }
  if (key.includes('design')) return 'Se está diseñando la solución (UI/UX, arquitectura o contrato técnico) antes de programar.'
  if (key.includes('scop') || key.includes('plan') || key.includes('triage') || key.includes('refine')) {
    return 'Se está definiendo el alcance, requisitos y esfuerzo antes de diseñar o implementar.'
  }
  if (key.includes('block') || key.includes('hold')) return 'Trabajo detenido temporalmente por un bloqueo o dependencia pendiente.'
  return 'Estado personalizado del workflow del proyecto.'
}

const FALLBACK_TAG_COLORS = [
  '#3b82f6',
  '#ef4444',
  '#8b5cf6',
  '#f97316',
  '#0ea5e9',
  '#ec4899',
  '#14b8a6',
  '#eab308',
  '#06b6d4',
  '#dc2626',
]

export function tagColor(name: string, catalog?: ReadonlyArray<{ name: string; color: string }> | null): string {
  const found = catalog?.find((tag) => tag.name === name)
  if (found && /^#[0-9a-fA-F]{6}$/.test(found.color)) return found.color.toLowerCase()
  return FALLBACK_TAG_COLORS[hashString(name) % FALLBACK_TAG_COLORS.length]
}

export function tagChipStyle(
  name: string,
  catalog?: ReadonlyArray<{ name: string; color: string }> | null,
): Record<string, string> {
  const color = tagColor(name, catalog)
  return {
    backgroundColor: color + '33',
    color,
    boxShadow: `inset 0 0 0 1px ${color}66`,
  }
}

const FALLBACK_STATUS_COLORS = [
  '#60a5fa',
  '#a78bfa',
  '#f472b6',
  '#34d399',
  '#fbbf24',
  '#22d3ee',
  '#fb923c',
  '#818cf8',
  '#4ade80',
  '#e879f9',
  '#2dd4bf',
  '#facc15',
]

const KNOWN_STATUS_COLORS: Record<string, string> = {
  backlog: '#94a3b8',
  open: '#60a5fa',
  todo: '#5b9bd5',
  'to do': '#5b9bd5',
  scoping: '#2bb3a3',
  planning: '#2bb3a3',
  triage: '#fb923c',
  'in design': '#e066b8',
  design: '#e066b8',
  'in development': '#8b7cf6',
  development: '#8b7cf6',
  'in progress': '#a78bfa',
  'in_progress': '#a78bfa',
  doing: '#a78bfa',
  'in progress.': '#a78bfa',
  testing: '#f0b132',
  qa: '#f0b132',
  'in review': '#38bdf8',
  in_review: '#38bdf8',
  review: '#38bdf8',
  'ready for deploy': '#2dd4bf',
  'ready to deploy': '#2dd4bf',
  'ready for release': '#2dd4bf',
  shipped: '#34d399',
  done: '#34d399',
  complete: '#34d399',
  completed: '#34d399',
  closed: '#34d399',
  blocked: '#f87171',
  'on hold': '#fbbf24',
  cancelled: '#94a3b8',
  canceled: '#94a3b8',
  archived: '#94a3b8',
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace('#', '')
  const full = clean.length === 3 ? clean.split('').map((c) => c + c).join('') : clean
  const n = parseInt(full, 16)
  const r = (n >> 16) & 255
  const g = (n >> 8) & 255
  const b = n & 255
  return `rgba(${r}, ${g}, ${b}, ${alpha})`
}

export function statusLabel(raw: string): string {
  const clean = (raw ?? '').trim()
  if (!clean) return 'Unset'
  return clean
    .replace(/[_-]+/g, ' ')
    .split(/\s+/)
    .map((word) => (word ? word[0].toUpperCase() + word.slice(1) : word))
    .join(' ')
}

export function statusStyle(status: string): StatusStyle {
  const raw = (status ?? '').trim()
  const key = raw.toLowerCase().replace(/[_-]+/g, ' ').replace(/\s+/g, ' ')
  let color = KNOWN_STATUS_COLORS[key]
  if (!color) {
    // Partial matches for common compound states such as "in development (frontend)".
    if (key.includes('review')) color = '#38bdf8'
    else if (key.includes('deploy') || key.includes('release')) color = '#2dd4bf'
    else if (key.includes('test') || key.includes('qa')) color = '#f0b132'
    else if (key.includes('design')) color = '#e066b8'
    else if (key.includes('progress') || key.includes('doing') || key.includes('development') || key.includes('dev'))
      color = '#a78bfa'
    else if (key.includes('done') || key.includes('ship') || key.includes('complete')) color = '#34d399'
    else if (key.includes('block')) color = '#f87171'
    else if (key.includes('backlog')) color = '#94a3b8'
    else color = FALLBACK_STATUS_COLORS[hashString(key || raw) % FALLBACK_STATUS_COLORS.length]
  }
  return {
    name: raw,
    label: statusLabel(raw),
    color,
    bg: hexToRgba(color, 0.14),
    border: hexToRgba(color, 0.32),
  }
}

export interface PriorityInfo {
  value: number
  label: string
  color: string
  bg: string
}

export const PRIORITY_FILTER_OPTIONS: number[] = [4, 3, 2, 1, 0]

export function priorityInfo(value: number | null | undefined): PriorityInfo {
  const v = typeof value === 'number' && Number.isFinite(value) ? value : 0
  if (v >= 4) return { value: 4, label: 'Urgent', color: '#f87171', bg: 'rgba(248,113,113,0.14)' }
  if (v === 3) return { value: 3, label: 'High', color: '#fb923c', bg: 'rgba(251,146,60,0.14)' }
  if (v === 2) return { value: 2, label: 'Normal', color: '#60a5fa', bg: 'rgba(96,165,250,0.14)' }
  if (v === 1) return { value: 1, label: 'Low', color: '#9ca3af', bg: 'rgba(156,163,175,0.14)' }
  return { value: 0, label: 'None', color: '#6b7280', bg: 'rgba(107,114,128,0.12)' }
}

export function priorityLabel(value: number | null | undefined): string {
  return priorityInfo(value).label
}

export function parseDate(iso: string | null | undefined): Date | null {
  if (!iso) return null
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? null : d
}

export function formatDate(iso: string | null | undefined, opts?: { withYear?: boolean }): string {
  const d = parseDate(iso)
  if (!d) return '—'
  const now = new Date()
  const sameYear = d.getFullYear() === now.getFullYear()
  const withYear = opts?.withYear ?? !sameYear
  return d.toLocaleDateString(undefined, {
    month: 'short',
    day: 'numeric',
    ...(withYear ? { year: 'numeric' } : {}),
  })
}

export function formatDateTime(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return iso ? String(iso) : '—'
  return d.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

export function formatTime(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return '—'
  return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

export function relativeTime(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return '—'
  const diffMs = Date.now() - d.getTime()
  const future = diffMs < 0
  const abs = Math.abs(diffMs)
  const sec = Math.round(abs / 1000)
  let label: string
  if (sec < 10) return future ? 'in a moment' : 'just now'
  if (sec < 60) label = `${sec}s`
  else if (sec < 3600) label = `${Math.round(sec / 60)}m`
  else if (sec < 86400) label = `${Math.round(sec / 3600)}h`
  else if (sec < 86400 * 30) label = `${Math.round(sec / 86400)}d`
  else label = formatDate(iso)
  if (label.endsWith('d') || label.includes(',')) return future ? `in ${label}` : label
  return future ? `in ${label}` : `${label} ago`
}

export function formatDuration(totalSeconds: number | null | undefined): string {
  const s = Math.max(0, Math.round(Number(totalSeconds) || 0))
  if (s < 60) return `${s}s`
  if (s < 3600) {
    const m = Math.floor(s / 60)
    const rem = s % 60
    return rem ? `${m}m ${rem}s` : `${m}m`
  }
  if (s < 86400) {
    const h = Math.floor(s / 3600)
    const m = Math.round((s % 3600) / 60)
    return m ? `${h}h ${m}m` : `${h}h`
  }
  const d = Math.floor(s / 86400)
  const h = Math.round((s % 86400) / 3600)
  return h ? `${d}d ${h}h` : `${d}d`
}

export function shortHash(value: string | null | undefined, head = 10, tail = 4): string {
  const v = value ?? ''
  if (!v) return '—'
  if (v.length <= head + tail + 1) return v
  return `${v.slice(0, head)}…${v.slice(-tail)}`
}

export function shortId(value: string | null | undefined): string {
  const v = value ?? ''
  if (!v) return '—'
  if (v.length <= 16) return v
  return `${v.slice(0, 8)}…${v.slice(-4)}`
}

export function toDatetimeLocalValue(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function datetimeLocalToRFC3339(value: string): string | undefined {
  if (!value) return undefined
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return undefined
  return d.toISOString()
}

export function isLeaseActive(task: Pick<Task, 'lease_id' | 'lease_expires_at'> | null | undefined): boolean {
  if (!task?.lease_id || !task.lease_expires_at) return false
  const d = parseDate(task.lease_expires_at)
  return !!d && d.getTime() > Date.now()
}

export function leaseCountdown(iso: string | null | undefined): string {
  const d = parseDate(iso)
  if (!d) return ''
  const diff = Math.round((d.getTime() - Date.now()) / 1000)
  if (diff <= 0) return `expired ${formatDuration(-diff)} ago`
  return `expires in ${formatDuration(diff)}`
}

export function allowedTransitions(workflow: Workflow | null | undefined, fromStatus: string): string[] {
  if (!workflow) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const t of workflow.definition.transitions ?? []) {
    if (t.from === fromStatus && t.to !== fromStatus && !seen.has(t.to)) {
      seen.add(t.to)
      out.push(t.to)
    }
  }
  return out
}

export interface StatusSectionDef {
  name: string
  label: string
  wip_limit?: number | null
}

export function orderedStatuses(workflow: Workflow | null | undefined, tasks: Task[]): StatusSectionDef[] {
  const out: StatusSectionDef[] = []
  const seen = new Set<string>()
  for (const state of workflow?.definition?.states ?? []) {
    if (!state?.name || seen.has(state.name)) continue
    seen.add(state.name)
    out.push({ name: state.name, label: statusLabel(state.name), wip_limit: state.wip_limit ?? null })
  }
  for (const task of tasks) {
    if (!task.status || seen.has(task.status)) continue
    seen.add(task.status)
    out.push({ name: task.status, label: statusLabel(task.status), wip_limit: null })
  }
  return out
}

export function wipLimitFor(workflow: Workflow | null | undefined, statusName: string): number | null {
  const state = (workflow?.definition?.states ?? []).find((s) => s.name === statusName)
  return state?.wip_limit ?? null
}

export function initialStatusOf(workflow: Workflow | null | undefined, tasks: Task[]): string {
  if (workflow?.definition?.initial_state) return workflow.definition.initial_state
  const ordered = orderedStatuses(null, tasks)
  return ordered[0]?.name ?? 'todo'
}

export function parseEvidence(raw: string | null | undefined): string[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) return parsed.map((v) => String(v)).filter((v) => v.trim() !== '')
  } catch {
    // fall through to plain text handling
  }
  return String(raw)
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean)
}

export function prettyJson(raw: string | null | undefined): string {
  if (!raw) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

export function pluralize(count: number, singular: string, plural?: string): string {
  return count === 1 ? singular : (plural ?? singular + 's')
}

export function statesFromWorkflow(workflow: Workflow | null | undefined): StateDef[] {
  return workflow?.definition?.states ?? []
}

export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // fall through to legacy path
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

export function clampInt(value: unknown, min: number, max: number, fallback: number): number {
  const n = typeof value === 'number' ? value : parseInt(String(value ?? ''), 10)
  if (!Number.isFinite(n)) return fallback
  return Math.min(max, Math.max(min, Math.round(n)))
}
