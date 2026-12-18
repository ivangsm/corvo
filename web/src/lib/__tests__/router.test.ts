import { afterAll, describe, expect, test } from 'bun:test'
import { buildHash, goBack, goForward, initRouter, navigate, parseHash, resetRouter, route, setQuery, useRoute } from '../router'
import { goTo } from '../nav'
import { activeProjectId } from '../store'

interface FakeWindow {
  location: { hash: string }
  history: { replaceState: (data: unknown, title: string, url: string) => void }
  addEventListener: (type: string, fn: () => void) => void
  localStorage: {
    getItem: (key: string) => string | null
    setItem: (key: string, value: string) => void
    removeItem: (key: string) => void
  }
  setTimeout: (fn: () => void, ms: number) => number
}

const listeners: Record<string, Array<() => void>> = {}
const storage = new Map<string, string>()
const replaceCalls: string[] = []

const fakeWindow: FakeWindow = {
  location: { hash: '' },
  history: {
    replaceState(_data, _title, url) {
      replaceCalls.push(url)
      if (url.startsWith('#')) fakeWindow.location.hash = url
    },
  },
  addEventListener(type, fn) {
    ;(listeners[type] ??= []).push(fn)
  },
  localStorage: {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => { storage.set(key, value) },
    removeItem: (key) => { storage.delete(key) },
  },
  setTimeout: () => 1,
}

const originalWindow = (globalThis as { window?: unknown }).window
Object.defineProperty(globalThis, 'window', { value: fakeWindow, configurable: true, writable: true })

afterAll(() => {
  if (originalWindow === undefined) delete (globalThis as { window?: unknown }).window
  else Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true, writable: true })
})

describe('hash parsing and building', () => {
  test('parseHash normalizes defaults, paths and query values', () => {
    expect(parseHash('')).toEqual({ path: '/home', query: {}, hash: '#/home' })
    expect(parseHash('#')).toEqual({ path: '/home', query: {}, hash: '#/home' })
    expect(parseHash('#projects')).toEqual({ path: '/projects', query: {}, hash: '#/projects' })
    expect(parseHash('#/projects/p1?project=abc&task=&x=1')).toEqual({
      path: '/projects/p1',
      query: { project: 'abc', x: '1' },
      hash: '#/projects/p1?project=abc&x=1',
    })
    expect(parseHash('#?project=x')).toEqual({ path: '/', query: { project: 'x' }, hash: '#/?project=x' })
    expect(parseHash('#/board?q=a+b')).toEqual({ path: '/board', query: { q: 'a b' }, hash: '#/board?q=a+b' })
  })

  test('buildHash omits nullish/empty values and ensures leading slash', () => {
    expect(buildHash('home')).toBe('#/home')
    expect(buildHash('/home', {})).toBe('#/home')
    expect(buildHash('/home', { project: 'p 1', task: undefined, q: null, empty: '' })).toBe('#/home?project=p+1')
  })
})

describe('router navigation', () => {
  test('initRouter is idempotent and keeps the default /home route', () => {
    // Module state and globals can be shared across test files in Bun, so
    // initRouter may already have run once; calling it again must be harmless.
    resetRouter()
    fakeWindow.location.hash = ''
    initRouter()
    initRouter()
    expect(route.path).toBe('/home')
    expect(route.query).toEqual({})

    const { canBack, canForward } = useRoute()
    expect(canBack.value).toBe(false)
    expect(canForward.value).toBe(false)
  })

  test('navigate updates route, history stack and repeated navigation is a no-op', () => {
    navigate('/projects/p1', { project: 'p1', task: null })
    expect(route.path).toBe('/projects/p1')
    expect(route.query).toEqual({ project: 'p1' })
    expect(fakeWindow.location.hash).toBe('#/projects/p1?project=p1')
    const { canBack, canForward } = useRoute()
    expect(canBack.value).toBe(true)
    expect(canForward.value).toBe(false)

    navigate('/projects/p1', { project: 'p1' })
    expect(canBack.value).toBe(true)
    expect(fakeWindow.location.hash).toBe('#/projects/p1?project=p1')
  })

  test('setQuery adds, removes and replaces query parameters', () => {
    navigate('/home', {})
    setQuery({ assignee: 'prn_1', search: 'bug' })
    expect(route.path).toBe('/home')
    expect(route.query).toEqual({ assignee: 'prn_1', search: 'bug' })
    expect(fakeWindow.location.hash).toBe('#/home?assignee=prn_1&search=bug')

    setQuery({ search: '' })
    expect(route.query).toEqual({ assignee: 'prn_1' })
    expect(fakeWindow.location.hash).toBe('#/home?assignee=prn_1')

    const beforeReplace = replaceCalls.length
    setQuery({ priority: '2' }, { replace: true })
    expect(route.query).toEqual({ assignee: 'prn_1', priority: '2' })
    expect(replaceCalls.length).toBe(beforeReplace + 1)
    expect(fakeWindow.location.hash).toBe('#/home?assignee=prn_1&priority=2')

    const beforeNoop = replaceCalls.length
    setQuery({ priority: '2' }, { replace: true })
    expect(replaceCalls.length).toBe(beforeNoop)
  })

  test('goBack/goForward traverse the stack and resetRouter restores /home', () => {
    resetRouter()
    expect(route.path).toBe('/home')
    expect(fakeWindow.location.hash).toBe('#/home')

    navigate('/tasks', { project: 'p1' })
    navigate('/board', { project: 'p1' })
    const { canBack, canForward } = useRoute()
    expect(canBack.value).toBe(true)
    expect(canForward.value).toBe(false)

    goBack()
    expect(route.path).toBe('/tasks')
    expect(route.query).toEqual({ project: 'p1' })
    expect(canBack.value).toBe(true)
    expect(canForward.value).toBe(true)

    goForward()
    expect(route.path).toBe('/board')
    expect(canForward.value).toBe(false)

    goBack()
    goBack()
    expect(route.path).toBe('/home')
    expect(canBack.value).toBe(false)

    resetRouter()
    expect(route.path).toBe('/home')
    expect(route.query).toEqual({})
  })

  test('goTo carries the active project into the route', () => {
    resetRouter()
    activeProjectId.value = 'prj_active'
    goTo('/tasks')
    expect(route.path).toBe('/tasks')
    expect(route.query).toEqual({ project: 'prj_active' })
    expect(fakeWindow.location.hash).toBe('#/tasks?project=prj_active')

    activeProjectId.value = ''
    goTo('/tasks')
    expect(route.query).toEqual({})
    expect(fakeWindow.location.hash).toBe('#/tasks')
  })
})
