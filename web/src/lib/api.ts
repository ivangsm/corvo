// CSRF token for the current SPA session. Kept in memory only; the session
// itself lives in an HttpOnly cookie managed by the server.
let csrfToken = ''

export function setCsrfToken(token: string) {
  csrfToken = token
}

export interface ApiErrorDetails {
  [key: string]: unknown
}

export class ApiError extends Error {
  status: number
  code: string
  details?: ApiErrorDetails
  retryable: boolean
  requestId?: string
  network: boolean

  constructor(opts: {
    status: number
    code: string
    message: string
    details?: ApiErrorDetails
    retryable?: boolean
    requestId?: string
    network?: boolean
  }) {
    super(opts.message)
    this.name = 'ApiError'
    this.status = opts.status
    this.code = opts.code
    this.details = opts.details
    this.retryable = opts.retryable ?? false
    this.requestId = opts.requestId
    this.network = opts.network ?? false
  }

  get isNotFound(): boolean {
    return this.status === 404 || this.code === 'not_found'
  }
}

export function errorText(err: unknown, fallback = 'Unexpected error'): string {
  if (err instanceof ApiError) {
    let msg = err.message || fallback
    const reason = err.details?.['reason']
    if (typeof reason === 'string' && reason && !msg.includes(reason)) {
      msg += ` (${reason})`
    }
    return msg
  }
  if (err instanceof Error && err.message) return err.message
  if (typeof err === 'string' && err) return err
  return fallback
}

export function errorDetail(err: unknown): string | undefined {
  if (err instanceof ApiError) {
    const parts: string[] = []
    if (err.code) parts.push(err.code)
    if (err.requestId) parts.push(`request ${err.requestId}`)
    return parts.length ? parts.join(' · ') : undefined
  }
  return undefined
}

type QueryValue = string | number | boolean | undefined | null

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  body?: unknown
  query?: Record<string, QueryValue>
  handleUnauthorized?: boolean
}

let unauthorizedHandler: (() => void) | null = null

export function setUnauthorizedHandler(fn: () => void) {
  unauthorizedHandler = fn
}

export function buildUrl(path: string, query?: Record<string, QueryValue>): string {
  if (!query) return path
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === '') continue
    params.set(key, String(value))
  }
  const qs = params.toString()
  return qs ? `${path}?${qs}` : path
}

export async function apiRequest<T = unknown>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = opts.method ?? 'GET'
  const headers: Record<string, string> = {
    Accept: 'application/json',
  }
  const mutating = method !== 'GET'
  if (mutating && csrfToken) headers['X-CSRF-Token'] = csrfToken
  const init: RequestInit = { method, headers, credentials: 'same-origin' }
  if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(opts.body)
  }

  let response: Response
  try {
    response = await fetch(buildUrl(path, opts.query), init)
  } catch {
    throw new ApiError({
      status: 0,
      code: 'network_error',
      message: 'Could not reach the Corvo server. Check that it is running and try again.',
      network: true,
      retryable: true,
    })
  }

  if (response.status === 204) return undefined as T

  const raw = await response.text()
  let payload: unknown = undefined
  if (raw) {
    try {
      payload = JSON.parse(raw)
    } catch {
      payload = undefined
    }
  }

  if (!response.ok) {
    const envelope = (payload as { error?: Record<string, unknown> } | undefined)?.error
    const code = typeof envelope?.['code'] === 'string' ? (envelope['code'] as string) : `http_${response.status}`
    const message =
      typeof envelope?.['message'] === 'string' && envelope['message']
        ? (envelope['message'] as string)
        : `Request failed with status ${response.status}`
    const details =
      envelope?.['details'] && typeof envelope['details'] === 'object'
        ? (envelope['details'] as ApiErrorDetails)
        : undefined
    const retryable = envelope?.['retryable'] === true
    const requestId = typeof envelope?.['request_id'] === 'string' ? (envelope['request_id'] as string) : undefined
    const err = new ApiError({ status: response.status, code, message, details, retryable, requestId })
    const handleUnauthorized = opts.handleUnauthorized !== false
    if (response.status === 401 && handleUnauthorized) {
      unauthorizedHandler?.()
    }
    throw err
  }

  return payload as T
}

export function apiGet<T = unknown>(path: string, query?: Record<string, QueryValue>): Promise<T> {
  return apiRequest<T>(path, { method: 'GET', query })
}

export function apiPost<T = unknown>(path: string, body?: unknown): Promise<T> {
  return apiRequest<T>(path, { method: 'POST', body: body ?? {} })
}

export function apiPut<T = unknown>(path: string, body?: unknown): Promise<T> {
  return apiRequest<T>(path, { method: 'PUT', body: body ?? {} })
}

export function apiPatch<T = unknown>(path: string, body?: unknown): Promise<T> {
  return apiRequest<T>(path, { method: 'PATCH', body: body ?? {} })
}

export function apiDelete<T = unknown>(path: string): Promise<T> {
  return apiRequest<T>(path, { method: 'DELETE' })
}
