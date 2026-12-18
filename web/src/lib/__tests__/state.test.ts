import { afterAll, beforeEach, describe, expect, test } from 'bun:test'
import { clearTaskFilters, filtersAreActive, taskViewState } from '../taskViewState'
import { closeAllModals, openProjectModal, openSearch, openWorkspaceModal, ui } from '../ui'
import { addTaskState, closeAddTask, openAddTask } from '../taskModal'
import { isTopOverlay, popOverlay, pushOverlay } from '../overlay'
import {
  dismissToast,
  pushToast,
  toastError,
  toastInfo,
  toastState,
  toastSuccess,
  toastWarning,
} from '../toast'

interface TimerCall {
  fn: () => void
  ms: number
}

const timers: TimerCall[] = []
const originalWindow = (globalThis as { window?: unknown }).window
const originalSetTimeout = globalThis.setTimeout

const fakeWindow = {
  setTimeout(fn: () => void, ms: number) {
    timers.push({ fn, ms })
    return timers.length
  },
  location: { hash: '' },
  history: { replaceState: () => {} },
  addEventListener: () => {},
  localStorage: {
    getItem: () => null,
    setItem: () => {},
    removeItem: () => {},
  },
  isSecureContext: false,
}
Object.defineProperty(globalThis, 'window', { value: fakeWindow, configurable: true, writable: true })

afterAll(() => {
  if (originalWindow === undefined) delete (globalThis as { window?: unknown }).window
  else Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true, writable: true })
  globalThis.setTimeout = originalSetTimeout
})

beforeEach(() => {
  timers.length = 0
  taskViewState.search = ''
  taskViewState.assignee = ''
  taskViewState.priority = ''
  taskViewState.status = ''
  taskViewState.groupMode = 'status'
  taskViewState.resetExpanded = 0
  closeAllModals()
  ui.mobileNav = false
  closeAddTask()
  addTaskState.parentTaskId = null
  addTaskState.targetStatus = null
  for (const item of [...toastState().items]) dismissToast(item.id)
})

describe('taskViewState filters', () => {
  test('filtersAreActive ignores whitespace-only search and detects each filter', () => {
    expect(filtersAreActive()).toBe(false)
    taskViewState.search = '   '
    expect(filtersAreActive()).toBe(false)
    taskViewState.search = ' bug '
    expect(filtersAreActive()).toBe(true)
    taskViewState.search = ''
    taskViewState.assignee = 'prn_1'
    expect(filtersAreActive()).toBe(true)
    taskViewState.assignee = ''
    taskViewState.priority = '0'
    expect(filtersAreActive()).toBe(true)
    taskViewState.priority = ''
    taskViewState.status = 'blocked'
    expect(filtersAreActive()).toBe(true)
  })

  test('clearTaskFilters resets all filter fields but keeps view options', () => {
    taskViewState.search = 'x'
    taskViewState.assignee = 'prn_1'
    taskViewState.priority = '3'
    taskViewState.status = 'todo'
    taskViewState.groupMode = 'subtasks'
    taskViewState.resetExpanded = 2

    clearTaskFilters()

    expect(taskViewState.search).toBe('')
    expect(taskViewState.assignee).toBe('')
    expect(taskViewState.priority).toBe('')
    expect(taskViewState.status).toBe('')
    expect(taskViewState.groupMode).toBe('subtasks')
    expect(taskViewState.resetExpanded).toBe(2)
  })
})

describe('ui modal state', () => {
  test('open/close helpers toggle only the intended flags', () => {
    expect(ui).toEqual({ workspaceModal: false, projectModal: false, searchOpen: false, mobileNav: false })
    openWorkspaceModal()
    expect(ui.workspaceModal).toBe(true)
    openProjectModal()
    expect(ui.projectModal).toBe(true)

    ui.mobileNav = true
    openSearch()
    expect(ui.searchOpen).toBe(true)
    expect(ui.mobileNav).toBe(false)

    closeAllModals()
    expect(ui.workspaceModal).toBe(false)
    expect(ui.projectModal).toBe(false)
    expect(ui.searchOpen).toBe(false)
  })
})

describe('task modal state', () => {
  test('openAddTask applies options and defaults', () => {
    openAddTask({ parentTaskId: 'tsk_parent', targetStatus: 'in_progress' })
    expect(addTaskState).toEqual({ open: true, parentTaskId: 'tsk_parent', targetStatus: 'in_progress' })

    closeAddTask()
    expect(addTaskState.open).toBe(false)

    openAddTask()
    expect(addTaskState).toEqual({ open: true, parentTaskId: null, targetStatus: null })
  })
})

describe('overlay stack', () => {
  test('tracks the topmost overlay in LIFO order', () => {
    const a = pushOverlay()
    const b = pushOverlay()
    expect(isTopOverlay(a)).toBe(false)
    expect(isTopOverlay(b)).toBe(true)
    popOverlay(b)
    expect(isTopOverlay(a)).toBe(true)
    popOverlay(b)
    expect(isTopOverlay(a)).toBe(true)
    popOverlay(a)
    expect(isTopOverlay(a)).toBe(false)
    expect(isTopOverlay(Symbol('unknown'))).toBe(false)
  })
})

describe('toast store', () => {
  test('pushToast assigns incrementing ids, records ttl timers and keeps at most 5 items', () => {
    const first = pushToast('success', 'Saved')
    expect(typeof first).toBe('number')
    expect(toastState().items).toEqual([{ id: first, kind: 'success', message: 'Saved', detail: undefined }])
    expect(timers).toHaveLength(1)
    expect(timers[0].ms).toBe(4500)

    const errorId = pushToast('error', 'Failed', 'boom')
    expect(errorId).toBeGreaterThan(first)
    expect(timers[1].ms).toBe(9000)
    expect(toastState().items[1]).toEqual({ id: errorId, kind: 'error', message: 'Failed', detail: 'boom' })

    for (let i = 0; i < 5; i++) pushToast('info', `msg ${i}`)
    expect(toastState().items).toHaveLength(5)
    expect(toastState().items[0].message).toBe('msg 0')
    expect(toastState().items[4].message).toBe('msg 4')
  })

  test('dismissToast removes only the matching item and timer callbacks dismiss', () => {
    const a = pushToast('success', 'A')
    const b = pushToast('info', 'B')
    dismissToast(999999)
    expect(toastState().items).toHaveLength(2)
    dismissToast(a)
    expect(toastState().items.map((item) => item.id)).toEqual([b])

    const c = pushToast('warning', 'C')
    const timer = timers[timers.length - 1]
    timer.fn()
    expect(toastState().items.some((item) => item.id === c)).toBe(false)
  })

  test('toast helper functions use the expected kinds', () => {
    toastSuccess('s')
    toastError('e', 'detail')
    toastWarning('w')
    toastInfo('i')
    expect(toastState().items.map((item) => [item.kind, item.message, item.detail])).toEqual([
      ['success', 's', undefined],
      ['error', 'e', 'detail'],
      ['warning', 'w', undefined],
      ['info', 'i', undefined],
    ])
  })
})
