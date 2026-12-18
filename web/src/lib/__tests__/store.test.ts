import { afterAll, beforeEach, describe, expect, test } from 'bun:test'
import * as api from '../api'
import { ApiError } from '../api'
import {
  bootstrap,
  loginError,
  loginPending,
  logout,
  me,
  principals,
  projects,
  sessionNotice,
  sessionState,
  signIn,
  workspaces,
} from '../store'
import { route } from '../router'
import { dismissToast, toastState } from '../toast'

interface FetchCall {
  url: string
  init: RequestInit
}

const storage = new Map<string, string>()
const listeners: Record<string, Array<() => void>> = {}
const timers: Array<() => void> = []
const realFetch = globalThis.fetch
const realWarn = console.warn
const originalWindow = (globalThis as { window?: unknown }).window

const fakeWindow = {
  location: { hash: '' },
  history: {
    replaceState(_data: unknown, _title: string, url: string) {
      if (url.startsWith('#')) fakeWindow.location.hash = url
    },
  },
  addEventListener(type: string, fn: () => void) {
    ;(listeners[type] ??= []).push(fn)
  },
  localStorage: {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => { storage.set(key, value) },
    removeItem: (key: string) => { storage.delete(key) },
  },
  setTimeout(fn: () => void, _ms: number) {
    timers.push(fn)
    return timers.length
  },
  isSecureContext: false,
}

Object.defineProperty(globalThis, 'window', { value: fakeWindow, configurable: true, writable: true })

afterAll(() => {
  globalThis.fetch = realFetch
  console.warn = realWarn
  if (originalWindow === undefined) delete (globalThis as { window?: unknown }).window
  else Object.defineProperty(globalThis, 'window', { value: originalWindow, configurable: true, writable: true })
})

const RAW_TOKEN = 'corvo_raw_secret_token_1234567890'
const CSRF = 'csrf-session-token-xyz'

const principal = {
  id: 'prn_1',
  org_id: 'org_1',
  kind: 'human',
  display_name: 'Ivan',
  email: 'ivan@example.com',
  role: 'owner',
  status: 'active',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

const session = {
  csrf_token: CSRF,
  principal,
  agent_profile: null,
  token: {
    id: 'tok_1',
    org_id: 'org_1',
    principal_id: 'prn_1',
    token_hint: 'corvo_...abcd',
    label: 'web',
    status: 'active',
    created_at: '2026-01-01T00:00:00Z',
  },
}

const workspace = {
  id: 'ws_1',
  org_id: 'org_1',
  name: 'Main',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

const project = {
  id: 'prj_1',
  org_id: 'org_1',
  workspace_id: 'ws_1',
  name: 'Corvo',
  description: '',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

const workflow = {
  id: 'wf_1',
  org_id: 'org_1',
  workspace_id: 'ws_1',
  project_id: 'prj_1',
  name: 'Default Workflow',
  version: 1,
  definition: {
    initial_state: 'todo',
    states: [{ name: 'todo' }, { name: 'done' }],
    transitions: [{ from: 'todo', to: 'done' }],
  },
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

const stats = {
  project_id: 'prj_1',
  tasks_total: 0,
  tasks_by_status: {},
  tasks_by_priority: {},
  claimed_tasks: 0,
  stuck_lease_tasks: 0,
  tracked_seconds_human: 0,
  tracked_seconds_agent: 0,
  handoffs_total: 0,
  transitions_total: 0,
  avg_cycle_seconds: 0,
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

let calls: FetchCall[] = []
let handler: (method: string, url: string, init: RequestInit) => Promise<Response>

function installFetch(fn: (method: string, url: string, init: RequestInit) => Promise<Response>) {
  handler = fn
  calls = []
  globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
    const requestInit = init ?? {}
    const method = requestInit.method ?? 'GET'
    calls.push({ url, init: requestInit })
    return handler(method, url, requestInit)
  }) as typeof fetch
}

function headersOf(call: FetchCall): Record<string, string> {
  return (call.init.headers ?? {}) as Record<string, string>
}

function directoryHandler(extra?: (method: string, url: string, init: RequestInit) => Promise<Response> | undefined) {
  return (method: string, url: string, init: RequestInit): Promise<Response> => {
    const overridden = extra?.(method, url, init)
    if (overridden) return overridden
    if (method === 'GET' && url === '/v1/workspaces') return Promise.resolve(json({ workspaces: [workspace] }))
    if (method === 'GET' && url === '/v1/projects') return Promise.resolve(json({ projects: [project] }))
    if (method === 'GET' && url === '/v1/principals') {
      return Promise.resolve(json({ principals: [principal], agent_profiles: [] }))
    }
    if (method === 'GET' && url === '/v1/projects/prj_1/workflow') return Promise.resolve(json(workflow))
    if (method === 'GET' && url === '/v1/projects/prj_1/tasks') return Promise.resolve(json({ tasks: [] }))
    if (method === 'GET' && url === '/v1/projects/prj_1/stats') return Promise.resolve(json(stats))
    return Promise.resolve(json({ error: { code: 'not_found', message: `unexpected ${method} ${url}` } }, 404))
  }
}

function expectNoAuthorizationHeaders() {
  for (const call of calls) {
    expect(headersOf(call)['Authorization']).toBeUndefined()
  }
}

beforeEach(() => {
  storage.clear()
  calls = []
  timers.length = 0
  loginError.value = ''
  sessionNotice.value = ''
  console.warn = () => {}
  for (const item of [...toastState().items]) dismissToast(item.id)
})

describe('session management', () => {
  test('signIn rejects a blank token without calling the server', async () => {
    installFetch(directoryHandler())
    const ok = await signIn('   ')
    expect(ok).toBe(false)
    expect(calls).toHaveLength(0)
    expect(loginError.value).toBe('Enter your API token to continue.')
  })

  test('signIn maps a 401 to an invalid-token error and stays guest', async () => {
    installFetch(() =>
      Promise.resolve(json({ error: { code: 'unauthenticated', message: 'Invalid token' } }, 401)),
    )
    const ok = await signIn('corvo_invalid')
    expect(ok).toBe(false)
    expect(sessionState.value).toBe('guest')
    expect(loginError.value).toBe('Invalid or expired token. Check the token and try again.')
    expect(calls).toHaveLength(1)
    const call = calls[0]
    expect(call.url).toBe('/v1/session')
    expect(call.init.method).toBe('POST')
    expect(call.init.body).toBe(JSON.stringify({ token: 'corvo_invalid' }))
    expect(call.init.credentials).toBe('same-origin')
    expect(headersOf(call)['Authorization']).toBeUndefined()
    expect(headersOf(call)['X-CSRF-Token']).toBeUndefined()
  })

  test('signIn posts the token, restores session state and keeps secrets out of localStorage', async () => {
    installFetch(
      directoryHandler((method, url) => {
        if (method === 'POST' && url === '/v1/session') return Promise.resolve(json(session))
        return undefined
      }),
    )

    const pending = signIn(`  ${RAW_TOKEN}  `)
    expect(loginPending.value).toBe(true)
    const ok = await pending
    expect(ok).toBe(true)
    expect(loginPending.value).toBe(false)
    expect(sessionState.value).toBe('authenticated')
    expect(me.value?.principal.id).toBe('prn_1')
    expect(loginError.value).toBe('')
    expect(workspaces.value.map((w) => w.id)).toEqual(['ws_1'])
    expect(projects.value.map((p) => p.id)).toEqual(['prj_1'])
    expect(principals.value.map((p) => p.id)).toEqual(['prn_1'])

    const loginCall = calls.find((call) => call.url === '/v1/session')!
    expect(loginCall.init.method).toBe('POST')
    expect(loginCall.init.body).toBe(JSON.stringify({ token: RAW_TOKEN }))
    expect(loginCall.init.credentials).toBe('same-origin')
    expect(headersOf(loginCall)['Authorization']).toBeUndefined()
    expect(headersOf(loginCall)['X-CSRF-Token']).toBeUndefined()
    expectNoAuthorizationHeaders()

    const projectCalls = calls.filter((call) => call.url.startsWith('/v1/projects/') || call.url === '/v1/projects')
    expect(projectCalls.length).toBeGreaterThan(0)
    for (const call of projectCalls) {
      expect(call.init.credentials).toBe('same-origin')
      expect((call.init.method ?? 'GET')).toBe('GET')
    }

    // The session token and CSRF token must never be written to browser storage.
    for (const [key, value] of storage.entries()) {
      expect(key.toLowerCase()).not.toContain('token')
      expect(key.toLowerCase()).not.toContain('csrf')
      expect(key).not.toContain(RAW_TOKEN)
      expect(value).not.toContain(RAW_TOKEN)
      expect(value).not.toContain(CSRF)
    }
    expect(storage.get('corvo_workspace')).toBe('ws_1')
    expect(storage.get('corvo_project')).toBe('prj_1')

    // The in-memory CSRF token is attached to subsequent mutating requests.
    installFetch(() => Promise.resolve(json(workspace)))
    await api.apiPost('/v1/workspaces', { name: 'Second' })
    expect(calls).toHaveLength(1)
    expect(headersOf(calls[0])['X-CSRF-Token']).toBe(CSRF)
    expect(headersOf(calls[0])['Authorization']).toBeUndefined()
  })

  test('logout revokes the session server-side, clears local state and warns on failure', async () => {
    // Ensure an authenticated session with CSRF state.
    installFetch(
      directoryHandler((method, url) => {
        if (method === 'POST' && url === '/v1/session') return Promise.resolve(json(session))
        if (method === 'DELETE' && url === '/v1/session') return Promise.resolve(new Response(null, { status: 204 }))
        return undefined
      }),
    )
    expect(await signIn(RAW_TOKEN)).toBe(true)

    calls = []
    await logout()
    expect(calls).toHaveLength(1)
    const deleteCall = calls[0]
    expect(deleteCall.url).toBe('/v1/session')
    expect(deleteCall.init.method).toBe('DELETE')
    expect(deleteCall.init.credentials).toBe('same-origin')
    expect(headersOf(deleteCall)['X-CSRF-Token']).toBe(CSRF)
    expect(headersOf(deleteCall)['Authorization']).toBeUndefined()

    expect(sessionState.value).toBe('guest')
    expect(me.value).toBeNull()
    expect(workspaces.value).toEqual([])
    expect(projects.value).toEqual([])
    expect(principals.value).toEqual([])
    expect(storage.has('corvo_workspace')).toBe(false)
    expect(storage.has('corvo_project')).toBe(false)
    expect(storage.has('corvo_agent_profiles')).toBe(false)
    expect(route.path).toBe('/home')

    // CSRF token was cleared with the session.
    installFetch(() => Promise.resolve(json({ ok: true })))
    await api.apiPost('/v1/workspaces', { name: 'After logout' })
    expect(headersOf(calls[0])['X-CSRF-Token']).toBeUndefined()
  })

  test('logout warns with a toast when server revocation fails', async () => {
    installFetch(
      directoryHandler((method, url) => {
        if (method === 'POST' && url === '/v1/session') return Promise.resolve(json(session))
        if (method === 'DELETE' && url === '/v1/session') {
          return Promise.resolve(json({ error: { code: 'internal', message: 'revoke failed' } }, 500))
        }
        return undefined
      }),
    )
    expect(await signIn(RAW_TOKEN)).toBe(true)
    calls = []
    await logout()

    expect(sessionState.value).toBe('guest')
    expect(me.value).toBeNull()
    const warnings = toastState().items.filter((item) => item.kind === 'warning')
    expect(warnings).toHaveLength(1)
    expect(warnings[0].message).toBe('Signed out locally, but the server session could not be revoked.')
    expect(warnings[0].detail).toBe('revoke failed')
  })

  test('bootstrap restores an existing session via GET /v1/session without Authorization', async () => {
    installFetch(
      directoryHandler((method, url) => {
        if (method === 'GET' && url === '/v1/session') return Promise.resolve(json(session))
        return undefined
      }),
    )

    await bootstrap()

    expect(sessionState.value).toBe('authenticated')
    expect(me.value?.principal.id).toBe('prn_1')
    expect(loginError.value).toBe('')
    const sessionCall = calls.find((call) => call.url === '/v1/session')!
    expect(sessionCall.init.method).toBe('GET')
    expect(sessionCall.init.credentials).toBe('same-origin')
    expect(headersOf(sessionCall)['Authorization']).toBeUndefined()
    expect(headersOf(sessionCall)['X-CSRF-Token']).toBeUndefined()
    expect(calls.some((call) => call.url === '/v1/workspaces')).toBe(true)
    expect(calls.some((call) => call.url === '/v1/projects')).toBe(true)
    expect(calls.some((call) => call.url === '/v1/principals')).toBe(true)
    expect(storage.get('corvo_workspace')).toBe('ws_1')
    expect(storage.get('corvo_project')).toBe('prj_1')
    expectNoAuthorizationHeaders()
  })

  test('an authenticated API 401 clears the session, sets a notice and resets the route', async () => {
    installFetch(
      directoryHandler((method, url) => {
        if (method === 'GET' && url === '/v1/projects') {
          return Promise.resolve(json({ error: { code: 'unauthenticated', message: 'Session expired' } }, 401))
        }
        return undefined
      }),
    )

    let caught: unknown
    try {
      await api.apiGet('/v1/projects')
    } catch (err) {
      caught = err
    }
    expect(caught).toBeInstanceOf(ApiError)
    expect((caught as ApiError).status).toBe(401)
    expect(sessionState.value).toBe('guest')
    expect(me.value).toBeNull()
    expect(sessionNotice.value).toBe('Your session has expired. Sign in again.')
    expect(workspaces.value).toEqual([])
    expect(projects.value).toEqual([])
    expect(storage.has('corvo_workspace')).toBe(false)
    expect(storage.has('corvo_project')).toBe(false)
    expect(route.path).toBe('/home')

    // CSRF token is cleared after the 401-triggered session reset.
    installFetch(() => Promise.resolve(json({ ok: true })))
    await api.apiPost('/v1/workspaces', { name: 'After expiry' })
    expect(headersOf(calls[0])['X-CSRF-Token']).toBeUndefined()
  })
})
