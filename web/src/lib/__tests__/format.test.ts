import { afterEach, describe, expect, test } from 'bun:test'
import {
  DEFAULT_WORKFLOW_NAME,
  allowedTransitions,
  avatarColor,
  avatarStyle,
  clampInt,
  copyToClipboard,
  datetimeLocalToRFC3339,
  defaultWorkflowDefinition,
  defaultWorkflowPayload,
  formatDate,
  formatDateTime,
  formatDuration,
  formatTime,
  hashString,
  initials,
  initialStatusOf,
  isLeaseActive,
  leaseCountdown,
  orderedStatuses,
  parseDate,
  parseEvidence,
  pluralize,
  prettyJson,
  priorityInfo,
  priorityLabel,
  PRIORITY_FILTER_OPTIONS,
  projectColor,
  relativeTime,
  statusDescription,
  statusProgress,
  tagChipStyle,
  tagColor,
  shortHash,
  shortId,
  statesFromWorkflow,
  statusLabel,
  statusStyle,
  toDatetimeLocalValue,
  wipLimitFor,
} from '../format'
import type { Task, Workflow } from '../types'

const realNow = Date.now
const realNavigator = globalThis.navigator
const realDocument = (globalThis as { document?: unknown }).document
const realWindow = (globalThis as { window?: unknown }).window

afterEach(() => {
  Date.now = realNow
  Object.defineProperty(globalThis, 'navigator', { value: realNavigator, configurable: true, writable: true })
  if (realDocument === undefined) delete (globalThis as { document?: unknown }).document
  else Object.defineProperty(globalThis, 'document', { value: realDocument, configurable: true, writable: true })
  if (realWindow === undefined) delete (globalThis as { window?: unknown }).window
  else Object.defineProperty(globalThis, 'window', { value: realWindow, configurable: true, writable: true })
})

function task(partial: Partial<Task> = {}): Task {
  return {
    id: 'tsk_1',
    org_id: 'org_1',
    workspace_id: 'ws_1',
    project_id: 'prj_1',
    workflow_id: 'wf_1',
    workflow_version: 1,
    title: 'Task',
    status: 'todo',
    priority: 0,
    attempts: 0,
    created_by: 'prn_1',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...partial,
  }
}

function workflow(partial: Partial<Workflow> = {}): Workflow {
  return {
    id: 'wf_1',
    org_id: 'org_1',
    workspace_id: 'ws_1',
    project_id: 'prj_1',
    name: DEFAULT_WORKFLOW_NAME,
    version: 1,
    definition: defaultWorkflowDefinition(),
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...partial,
  }
}

describe('workflow defaults', () => {
  test('defaultWorkflowDefinition exposes the canonical states and transitions', () => {
    const def = defaultWorkflowDefinition()
    expect(def.initial_state).toBe('todo')
    expect(def.states.map((s) => s.name)).toEqual(['todo', 'in_progress', 'in_review', 'done'])
    expect(def.transitions).toContainEqual({ from: 'todo', to: 'in_progress' })
    expect(def.transitions).toContainEqual({ from: 'in_progress', to: 'todo' })
    expect(def.transitions).not.toContainEqual({ from: 'done', to: 'todo' })
  })

  test('defaultWorkflowPayload wraps the definition with its name', () => {
    const payload = defaultWorkflowPayload()
    expect(payload.name).toBe('Default Workflow')
    expect(payload.definition.initial_state).toBe('todo')
    expect(payload.definition.states).toHaveLength(4)
  })
})

describe('identity helpers', () => {
  test('initials handles empty, short and multi-word names', () => {
    expect(initials(null)).toBe('?')
    expect(initials(undefined)).toBe('?')
    expect(initials('   ')).toBe('?')
    expect(initials('ada')).toBe('AD')
    expect(initials('Ada Lovelace')).toBe('AL')
    expect(initials('  grace   brewster  hopper ')).toBe('GH')
  })

  test('hashString is deterministic unsigned 32-bit', () => {
    expect(hashString('corvo')).toBe(hashString('corvo'))
    expect(hashString('corvo')).not.toBe(hashString('corvo!'))
    expect(hashString('')).toBe(0)
    const h = hashString('a long seed value')
    expect(h).toBeGreaterThanOrEqual(0)
    expect(h).toBeLessThanOrEqual(0xffffffff)
  })

  test('avatar and project colors are deterministic and tolerate null seeds', () => {
    const color = avatarColor('Ivan')
    expect(color).toBe(avatarColor('Ivan'))
    expect(color).toMatch(/^#[0-9a-f]{6}$/)
    expect(avatarColor(null)).toBe(avatarColor(''))
    expect(avatarStyle('Ivan')).toEqual({ backgroundColor: color })

    const pcolor = projectColor('prj_1')
    expect(pcolor).toBe(projectColor('prj_1'))
    expect(pcolor).toMatch(/^#[0-9a-f]{6}$/)
    expect(projectColor(undefined)).toBe(projectColor(''))
  })
})

describe('status helpers', () => {
  test('statusLabel normalizes underscores, dashes and casing', () => {
    expect(statusLabel('')).toBe('Unset')
    expect(statusLabel('   ')).toBe('Unset')
    expect(statusLabel('todo')).toBe('Todo')
    expect(statusLabel(' in_progress ')).toBe('In Progress')
    expect(statusLabel('in-review')).toBe('In Review')
    expect(statusLabel('ready_for_release')).toBe('Ready For Release')
  })

  test('statusStyle maps known states and partial matches', () => {
    const progress = statusStyle('in_progress')
    expect(progress).toEqual({
      name: 'in_progress',
      label: 'In Progress',
      color: '#a78bfa',
      bg: 'rgba(167, 139, 250, 0.14)',
      border: 'rgba(167, 139, 250, 0.32)',
    })

    expect(statusStyle('backlog').color).toBe('#94a3b8')
    expect(statusStyle('Ready-For-Release').color).toBe('#2dd4bf')
    expect(statusStyle('in review (frontend)').color).toBe('#38bdf8')
    expect(statusStyle('in development (frontend)').color).toBe('#a78bfa')
    expect(statusStyle('blocked by api').color).toBe('#f87171')
    expect(statusStyle('done (v2)').color).toBe('#34d399')
    expect(statusStyle('QA').color).toBe('#f0b132')
    expect(statusStyle('design').color).toBe('#e066b8')
    expect(statusStyle('custom-mystery-state').color).toBe(statusStyle('custom mystery state').color)
    const unknown = statusStyle('custom-mystery-state')
    expect(unknown.name).toBe('custom-mystery-state')
    expect(unknown.label).toBe('Custom Mystery State')
    expect(unknown.bg.startsWith('rgba(')).toBe(true)
  })
})

describe('priority helpers', () => {
  test('priorityInfo clamps and clamps nullish/non-finite values to None', () => {
    expect(priorityInfo(4)).toEqual({
      value: 4,
      label: 'Urgent',
      color: '#f87171',
      bg: 'rgba(248,113,113,0.14)',
    })
    expect(priorityInfo(99).value).toBe(4)
    expect(priorityInfo(3).label).toBe('High')
    expect(priorityInfo(2).label).toBe('Normal')
    expect(priorityInfo(1).label).toBe('Low')
    for (const empty of [0, -1, null, undefined, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(priorityInfo(empty)).toEqual({
        value: 0,
        label: 'None',
        color: '#6b7280',
        bg: 'rgba(107,114,128,0.12)',
      })
    }
  })

  test('priorityLabel and filter options', () => {
    expect(priorityLabel(3)).toBe('High')
    expect(priorityLabel(undefined)).toBe('None')
    expect(PRIORITY_FILTER_OPTIONS).toEqual([4, 3, 2, 1, 0])
  })
})

describe('date and time formatting', () => {
  test('parseDate rejects empty and invalid values', () => {
    expect(parseDate(null)).toBeNull()
    expect(parseDate(undefined)).toBeNull()
    expect(parseDate('')).toBeNull()
    expect(parseDate('not-a-date')).toBeNull()
    expect(parseDate('2026-01-02T03:04:05Z')?.toISOString()).toBe('2026-01-02T03:04:05.000Z')
  })

  test('formatDate and formatDateTime handle invalid input', () => {
    expect(formatDate(null)).toBe('—')
    expect(formatDate('garbage')).toBe('—')
    expect(formatDateTime(null)).toBe('—')
    expect(formatDateTime('')).toBe('—')
    expect(formatDateTime('garbage')).toBe('garbage')
    expect(formatTime(null)).toBe('—')
    expect(formatTime('garbage')).toBe('—')
  })

  test('formatDate/formatDateTime/formatTime use locale formatting for valid dates', () => {
    const d = new Date(2024, 5, 15, 9, 5, 7)
    const iso = d.toISOString()
    expect(formatDate(iso, { withYear: true })).toBe(
      d.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' }),
    )
    expect(formatDateTime(iso)).toBe(
      d.toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        year: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      }),
    )
    expect(formatTime(iso)).toBe(
      d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' }),
    )

    const today = new Date()
    const sameYear = new Date(today.getFullYear(), 0, 5, 12, 0, 0).toISOString()
    expect(formatDate(sameYear)).toBe(
      new Date(sameYear).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }),
    )
  })

  test('relativeTime covers past, future and boundary buckets', () => {
    const now = Date.UTC(2026, 5, 15, 12, 0, 0)
    Date.now = () => now
    const at = (offsetMs: number) => new Date(now + offsetMs).toISOString()

    expect(relativeTime(null)).toBe('—')
    expect(relativeTime('garbage')).toBe('—')
    expect(relativeTime(at(0))).toBe('just now')
    expect(relativeTime(at(-5000))).toBe('just now')
    expect(relativeTime(at(3000))).toBe('in a moment')
    expect(relativeTime(at(-25000))).toBe('25s ago')
    expect(relativeTime(at(30000))).toBe('in 30s')
    expect(relativeTime(at(-120000))).toBe('2m ago')
    expect(relativeTime(at(120000))).toBe('in 2m')
    expect(relativeTime(at(-7200000))).toBe('2h ago')
    expect(relativeTime(at(-172800000))).toBe('2d')
    expect(relativeTime(at(172800000))).toBe('in 2d')
    expect(relativeTime(at(-86400000 * 40))).not.toBe('—')
  })

  test('formatDuration rounds and clamps', () => {
    expect(formatDuration(0)).toBe('0s')
    expect(formatDuration(-50)).toBe('0s')
    expect(formatDuration(null)).toBe('0s')
    expect(formatDuration(Number.NaN)).toBe('0s')
    expect(formatDuration(59)).toBe('59s')
    expect(formatDuration(60)).toBe('1m')
    expect(formatDuration(125)).toBe('2m 5s')
    expect(formatDuration(3600)).toBe('1h')
    expect(formatDuration(3660)).toBe('1h 1m')
    expect(formatDuration(86400)).toBe('1d')
    expect(formatDuration(90000)).toBe('1d 1h')
    expect(formatDuration(1.6)).toBe('2s')
  })

  test('datetime-local conversion round-trips and tolerates invalid input', () => {
    const d = new Date(2024, 5, 15, 9, 5, 30)
    expect(toDatetimeLocalValue(d.toISOString())).toBe('2024-06-15T09:05')
    expect(toDatetimeLocalValue(null)).toBe('')
    expect(toDatetimeLocalValue('garbage')).toBe('')

    expect(datetimeLocalToRFC3339('')).toBeUndefined()
    expect(datetimeLocalToRFC3339('not-a-date')).toBeUndefined()
    const local = '2024-06-15T09:05'
    expect(datetimeLocalToRFC3339(local)).toBe(new Date(local).toISOString())
  })

  test('lease activity and countdown', () => {
    const now = Date.UTC(2026, 5, 15, 12, 0, 0)
    Date.now = () => now
    expect(isLeaseActive(null)).toBe(false)
    expect(isLeaseActive({ lease_id: '', lease_expires_at: new Date(now + 1000).toISOString() })).toBe(false)
    expect(isLeaseActive({ lease_id: 'l1', lease_expires_at: null })).toBe(false)
    expect(isLeaseActive({ lease_id: 'l1', lease_expires_at: new Date(now + 5000).toISOString() })).toBe(true)
    expect(isLeaseActive({ lease_id: 'l1', lease_expires_at: new Date(now - 5000).toISOString() })).toBe(false)

    expect(leaseCountdown(null)).toBe('')
    expect(leaseCountdown('garbage')).toBe('')
    expect(leaseCountdown(new Date(now + 125000).toISOString())).toBe('expires in 2m 5s')
    expect(leaseCountdown(new Date(now - 65000).toISOString())).toBe('expired 1m 5s ago')
  })
})

describe('strings, hashes and JSON helpers', () => {
  test('shortHash and shortId preserve short values and abbreviate long ones', () => {
    expect(shortHash(null)).toBe('—')
    expect(shortHash('')).toBe('—')
    expect(shortHash('abcdef')).toBe('abcdef')
    expect(shortHash('0123456789abcdef0123')).toBe('0123456789…0123')
    expect(shortHash('0123456789abcdef', 4, 2)).toBe('0123…ef')

    expect(shortId(undefined)).toBe('—')
    expect(shortId('prj_12345678')).toBe('prj_12345678')
    expect(shortId('prj_1234567890abcdef')).toBe('prj_1234…cdef')
  })

  test('parseEvidence accepts JSON arrays, plaintext lines and invalid input', () => {
    expect(parseEvidence(null)).toEqual([])
    expect(parseEvidence('')).toEqual([])
    expect(parseEvidence('["a", "  ", 3]')).toEqual(['a', '3'])
    expect(parseEvidence('line one\n line two \r\n')).toEqual(['line one', 'line two'])
    expect(parseEvidence('{"json":"object"}')).toEqual(['{"json":"object"}'])
  })

  test('prettyJson pretty-prints valid JSON and returns invalid input verbatim', () => {
    expect(prettyJson(null)).toBe('')
    expect(prettyJson('{"a":1}')).toBe('{\n  "a": 1\n}')
    expect(prettyJson('{broken')).toBe('{broken')
  })

  test('pluralize and clampInt', () => {
    expect(pluralize(0, 'task')).toBe('tasks')
    expect(pluralize(1, 'task')).toBe('task')
    expect(pluralize(2, 'child', 'children')).toBe('children')
    expect(clampInt('15', 0, 10, 3)).toBe(10)
    expect(clampInt(2.6, 0, 10, 3)).toBe(3)
    expect(clampInt('abc', 0, 10, 4)).toBe(4)
    expect(clampInt(null, 0, 10, 4)).toBe(4)
    expect(clampInt(Number.POSITIVE_INFINITY, 0, 10, 4)).toBe(4)
  })

  test('copyToClipboard uses navigator.clipboard only in secure contexts', async () => {
    const writes: string[] = []
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      writable: true,
      value: { clipboard: { writeText: (text: string) => { writes.push(text); return Promise.resolve() } } },
    })
    ;(globalThis as { window?: unknown }).window = { isSecureContext: true }
    expect(await copyToClipboard('hello')).toBe(true)
    expect(writes).toEqual(['hello'])

    ;(globalThis as { window?: unknown }).window = { isSecureContext: false }
    expect(await copyToClipboard('fallback')).toBe(false)
    delete (globalThis as { window?: unknown }).window
  })
})

describe('workflow helpers', () => {
  test('allowedTransitions deduplicates and excludes self-transitions', () => {
    expect(allowedTransitions(null, 'todo')).toEqual([])
    const wf = workflow({
      definition: {
        initial_state: 'todo',
        states: [{ name: 'todo' }],
        transitions: [
          { from: 'todo', to: 'todo' },
          { from: 'todo', to: 'in_progress' },
          { from: 'todo', to: 'in_progress' },
          { from: 'todo', to: 'done' },
          { from: 'done', to: 'todo' },
        ],
      },
    })
    expect(allowedTransitions(wf, 'todo')).toEqual(['in_progress', 'done'])
    expect(allowedTransitions(wf, 'done')).toEqual(['todo'])
    expect(allowedTransitions(wf, 'unknown')).toEqual([])
  })

  test('orderedStatuses merges workflow states with ad-hoc task statuses', () => {
    const wf = workflow({
      definition: {
        initial_state: 'todo',
        states: [
          { name: 'todo', wip_limit: 3 },
          { name: 'in_progress' },
          { name: 'todo' },
          { name: '' },
        ],
        transitions: [],
      },
    })
    const sections = orderedStatuses(wf, [
      task({ id: 't1', status: 'todo' }),
      task({ id: 't2', status: 'blocked' }),
      task({ id: 't3', status: 'blocked' }),
    ])
    expect(sections).toEqual([
      { name: 'todo', label: 'Todo', wip_limit: 3 },
      { name: 'in_progress', label: 'In Progress', wip_limit: null },
      { name: 'blocked', label: 'Blocked', wip_limit: null },
    ])
    expect(orderedStatuses(null, [task({ status: '' })])).toEqual([])
  })

  test('wipLimitFor/initialStatusOf/statesFromWorkflow', () => {
    const wf = workflow({
      definition: {
        initial_state: '',
        states: [{ name: 'todo', wip_limit: 5 }, { name: 'done' }],
        transitions: [],
      },
    })
    expect(wipLimitFor(wf, 'todo')).toBe(5)
    expect(wipLimitFor(wf, 'done')).toBeNull()
    expect(wipLimitFor(null, 'todo')).toBeNull()
    expect(statesFromWorkflow(wf)).toHaveLength(2)
    expect(statesFromWorkflow(null)).toEqual([])

    const withInitial = workflow()
    expect(initialStatusOf(withInitial, [])).toBe('todo')
    expect(initialStatusOf(wf, [task({ status: 'blocked' })])).toBe('blocked')
    expect(initialStatusOf(null, [task({ status: 'backlog' })])).toBe('backlog')
    expect(initialStatusOf(null, [])).toBe('todo')
  })
})

describe('statusProgress', () => {
  test('maps statuses to ClickUp-like icon kinds and pie progress', () => {
    expect(statusProgress('backlog')).toEqual({ kind: 'dashed', percent: 0 })
    expect(statusProgress('')).toEqual({ kind: 'dashed', percent: 0 })
    expect(statusProgress('scoping')).toEqual({ kind: 'pie', percent: 22 })
    expect(statusProgress('in design')).toEqual({ kind: 'pie', percent: 35 })
    expect(statusProgress('in development')).toEqual({ kind: 'pie', percent: 50 })
    expect(statusProgress('in_progress')).toEqual({ kind: 'pie', percent: 50 })
    expect(statusProgress('in review')).toEqual({ kind: 'pie', percent: 70 })
    expect(statusProgress('testing')).toEqual({ kind: 'pie', percent: 82 })
    expect(statusProgress('shipped')).toEqual({ kind: 'check', percent: 100 })
    expect(statusProgress('done')).toEqual({ kind: 'check', percent: 100 })
    expect(statusProgress('cancelled')).toEqual({ kind: 'cancelled', percent: 0 })
  })
})

describe('statusDescription', () => {
  test('explains each known status and falls back for custom ones', () => {
    expect(statusDescription('backlog')).toContain('sin priorizar')
    expect(statusDescription('scoping')).toContain('alcance')
    expect(statusDescription('in_design')).toContain('diseñando')
    expect(statusDescription('in development')).toContain('implementando')
    expect(statusDescription('in review')).toContain('revisión')
    expect(statusDescription('testing')).toContain('QA')
    expect(statusDescription('shipped')).toContain('terminado')
    expect(statusDescription('cancelled')).toContain('descartado')
    expect(statusDescription('custom-mystery')).toContain('Estado personalizado')
  })
})

describe('tag colors', () => {
  test('uses catalog color when present and stable fallback otherwise', () => {
    const catalog = [{ name: 'bug', color: '#EF4444' }, { name: 'feature', color: '#3b82f6' }]
    expect(tagColor('bug', catalog)).toBe('#ef4444')
    expect(tagColor('feature', catalog)).toBe('#3b82f6')
    const fallback = tagColor('unknown', catalog)
    expect(fallback).toMatch(/^#[0-9a-f]{6}$/)
    expect(tagColor('unknown', catalog)).toBe(fallback)
    const style = tagChipStyle('bug', catalog)
    expect(style.color).toBe('#ef4444')
    expect(style.backgroundColor).toBe('#ef444433')
  })
})
