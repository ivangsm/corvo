import { computed, reactive } from 'vue'

export interface RouteState {
  path: string
  query: Record<string, string>
}

export const route = reactive<RouteState>({ path: '/home', query: {} })
const nav = reactive({ canBack: false, canForward: false })
const stack: string[] = []
let index = 0
let initialized = false

function updateNavFlags() {
  nav.canBack = index > 0
  nav.canForward = index < stack.length - 1
}

function parseHash(hash: string): { path: string; query: Record<string, string>; hash: string } {
  let raw = hash.replace(/^#/, '')
  if (!raw) raw = '/home'
  if (!raw.startsWith('/')) raw = '/' + raw
  const qIdx = raw.indexOf('?')
  const path = qIdx >= 0 ? raw.slice(0, qIdx) || '/home' : raw
  const query: Record<string, string> = {}
  if (qIdx >= 0) {
    const params = new URLSearchParams(raw.slice(qIdx + 1))
    params.forEach((value, key) => {
      if (value !== '') query[key] = value
    })
  }
  return { path, query, hash: buildHash(path, query) }
}

function buildHash(path: string, query?: Record<string, string | undefined | null>): string {
  const params = new URLSearchParams()
  if (query) {
    for (const [key, value] of Object.entries(query)) {
      if (value !== undefined && value !== null && value !== '') params.set(key, value)
    }
  }
  const qs = params.toString()
  return '#' + (path.startsWith('/') ? path : '/' + path) + (qs ? '?' + qs : '')
}

function applyHash(hash: string) {
  const parsed = parseHash(hash)
  route.path = parsed.path
  route.query = parsed.query
  updateNavFlags()
  return parsed.hash
}

function handleHashChange() {
  const parsed = parseHash(window.location.hash)
  if (stack.length && parsed.hash === stack[index]) {
    applyHash(parsed.hash)
    return
  }
  if (index > 0 && stack[index - 1] === parsed.hash) {
    index -= 1
  } else if (index < stack.length - 1 && stack[index + 1] === parsed.hash) {
    index += 1
  } else {
    stack.splice(index + 1)
    stack.push(parsed.hash)
    index = stack.length - 1
  }
  applyHash(parsed.hash)
}

export function initRouter() {
  if (initialized) return
  initialized = true
  const parsed = parseHash(window.location.hash)
  if (!window.location.hash) {
    window.history.replaceState(null, '', parsed.hash)
  }
  stack.splice(0, stack.length, parsed.hash)
  index = 0
  applyHash(parsed.hash)
  window.addEventListener('hashchange', handleHashChange)
}

export function navigate(path: string, query?: Record<string, string | undefined | null>) {
  const hash = buildHash(path, query)
  if (hash === stack[index]) {
    applyHash(hash)
    return
  }
  stack.splice(index + 1)
  stack.push(hash)
  index = stack.length - 1
  window.location.hash = hash
  applyHash(hash)
}

export function setQuery(patch: Record<string, string | undefined | null>, opts?: { replace?: boolean }) {
  const next: Record<string, string> = { ...route.query }
  for (const [key, value] of Object.entries(patch)) {
    if (value === undefined || value === null || value === '') delete next[key]
    else next[key] = value
  }
  const hash = buildHash(route.path, next)
  if (hash === buildHash(route.path, route.query)) return
  if (opts?.replace) {
    if (stack.length) stack[index] = hash
    window.history.replaceState(null, '', hash)
    applyHash(hash)
    return
  }
  stack.splice(index + 1)
  stack.push(hash)
  index = stack.length - 1
  window.location.hash = hash
  applyHash(hash)
}

export function goBack() {
  if (index > 0) {
    index -= 1
    window.location.hash = stack[index]
    applyHash(stack[index])
  }
}

export function goForward() {
  if (index < stack.length - 1) {
    index += 1
    window.location.hash = stack[index]
    applyHash(stack[index])
  }
}

export function resetRouter() {
  stack.splice(0, stack.length, '#/home')
  index = 0
  window.history.replaceState(null, '', '#/home')
  applyHash('#/home')
}

export function useRoute() {
  return {
    route,
    canBack: computed(() => nav.canBack),
    canForward: computed(() => nav.canForward),
  }
}

export { buildHash, parseHash }
