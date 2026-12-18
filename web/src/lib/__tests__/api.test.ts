import { afterAll, beforeEach, describe, expect, test } from 'bun:test'
import {
  ApiError,
  apiDelete,
  apiGet,
  apiPost,
  apiPut,
  apiRequest,
  buildUrl,
  errorDetail,
  errorText,
  setCsrfToken,
  setUnauthorizedHandler,
} from '../api'

interface FetchCall {
  url: string
  init: RequestInit
}

const realFetch = globalThis.fetch
let calls: FetchCall[] = []
let unauthorizedCalls = 0
let fetchHandler: (url: string, init: RequestInit) => Promise<Response>

function installFetch(handler: (url: string, init: RequestInit) => Promise<Response>) {
  fetchHandler = handler
  calls = []
  globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
    const requestInit = init ?? {}
    calls.push({ url, init: requestInit })
    return fetchHandler(url, requestInit)
  }) as typeof fetch
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function headersOf(call: FetchCall): Record<string, string> {
  return (call.init.headers ?? {}) as Record<string, string>
}

async function captureError(fn: () => Promise<unknown>): Promise<unknown> {
  try {
    await fn()
  } catch (err) {
    return err
  }
  throw new Error('expected promise to reject')
}

beforeEach(() => {
  setCsrfToken('')
  unauthorizedCalls = 0
  setUnauthorizedHandler(() => {
    unauthorizedCalls += 1
  })
  installFetch(() => Promise.reject(new Error('fetch not configured for this test')))
})

afterAll(() => {
  globalThis.fetch = realFetch
})

describe('buildUrl', () => {
  test('serializes defined query values and skips nullish/empty ones', () => {
    expect(buildUrl('/v1/items')).toBe('/v1/items')
    expect(buildUrl('/v1/items', undefined)).toBe('/v1/items')
    expect(buildUrl('/v1/items', {})).toBe('/v1/items')
    expect(
      buildUrl('/v1/items', {
        a: 0,
        b: false,
        c: '',
        d: null,
        e: undefined,
        f: 'a b',
        g: 'x/y',
      }),
    ).toBe('/v1/items?a=0&b=false&f=a+b&g=x%2Fy')
    expect(buildUrl('/v1/items', { skip: null, alsoSkip: undefined })).toBe('/v1/items')
  })
})

describe('apiRequest transport behavior', () => {
  test('GET is same-origin, JSON-only and never sends Authorization or CSRF', async () => {
    setCsrfToken('csrf-token-123')
    installFetch(() => Promise.resolve(json({ ok: true })))

    const result = await apiGet<{ ok: boolean }>('/v1/items', { limit: 10, empty: '' })

    expect(result).toEqual({ ok: true })
    expect(calls).toHaveLength(1)
    const [call] = calls
    expect(call.url).toBe('/v1/items?limit=10')
    expect(call.init.method).toBe('GET')
    expect(call.init.credentials).toBe('same-origin')
    expect(call.init.body).toBeUndefined()
    const headers = headersOf(call)
    expect(headers['Accept']).toBe('application/json')
    expect(headers['X-CSRF-Token']).toBeUndefined()
    expect(headers['Authorization']).toBeUndefined()
    expect(headers['Content-Type']).toBeUndefined()
  })

  test('mutating methods send X-CSRF-Token and JSON body; GET does not', async () => {
    setCsrfToken('csrf-token-123')
    installFetch(() => Promise.resolve(json({ id: 'obj_1' }, 201)))

    await apiPost('/v1/items', { name: 'Widget' })
    expect(calls[0].init.method).toBe('POST')
    expect(calls[0].init.credentials).toBe('same-origin')
    expect(calls[0].init.body).toBe('{"name":"Widget"}')
    expect(headersOf(calls[0])['X-CSRF-Token']).toBe('csrf-token-123')
    expect(headersOf(calls[0])['Content-Type']).toBe('application/json')
    expect(headersOf(calls[0])['Accept']).toBe('application/json')
    expect(headersOf(calls[0])['Authorization']).toBeUndefined()

    installFetch(() => Promise.resolve(json({ id: 'obj_2' })))
    await apiPost('/v1/items')
    expect(calls[0].init.body).toBe('{}')

    installFetch(() => Promise.resolve(json({ id: 'obj_3' })))
    await apiPut('/v1/items/obj_3', { name: 'Updated' })
    expect(calls[0].init.method).toBe('PUT')
    expect(calls[0].init.body).toBe('{"name":"Updated"}')
    expect(headersOf(calls[0])['X-CSRF-Token']).toBe('csrf-token-123')

    installFetch(() => Promise.resolve(new Response(null, { status: 204 })))
    const deleted = await apiDelete('/v1/items/obj_3')
    expect(deleted).toBeUndefined()
    expect(calls[0].init.method).toBe('DELETE')
    expect(calls[0].init.body).toBeUndefined()
    expect(headersOf(calls[0])['X-CSRF-Token']).toBe('csrf-token-123')
    expect(headersOf(calls[0])['Authorization']).toBeUndefined()
  })

  test('mutating requests without an in-memory CSRF token omit the header', async () => {
    setCsrfToken('')
    installFetch(() => Promise.resolve(json({ ok: true })))
    await apiRequest('/v1/items', { method: 'PATCH', body: { a: 1 } })
    expect(calls[0].init.method).toBe('PATCH')
    expect(headersOf(calls[0])['X-CSRF-Token']).toBeUndefined()
    expect(calls[0].init.body).toBe('{"a":1}')
  })

  test('204 responses resolve to undefined even for mutating calls', async () => {
    installFetch(() => Promise.resolve(new Response(null, { status: 204 })))
    expect(await apiRequest<void>('/v1/session', { method: 'DELETE' })).toBeUndefined()
  })
})

describe('apiRequest errors', () => {
  test('maps the server error envelope onto ApiError with helpers', async () => {
    installFetch(() =>
      Promise.resolve(
        json(
          {
            error: {
              code: 'validation_error',
              message: 'Invalid task',
              details: { reason: 'title too long', field: 'title' },
              retryable: true,
              request_id: 'req-123',
            },
          },
          422,
        ),
      ),
    )

    const caught = await captureError(() => apiRequest('/v1/tasks', { method: 'POST', body: {} }))
    expect(caught).toBeInstanceOf(ApiError)
    const err = caught as ApiError
    expect(err.name).toBe('ApiError')
    expect(err.status).toBe(422)
    expect(err.code).toBe('validation_error')
    expect(err.message).toBe('Invalid task')
    expect(err.details).toEqual({ reason: 'title too long', field: 'title' })
    expect(err.retryable).toBe(true)
    expect(err.requestId).toBe('req-123')
    expect(err.network).toBe(false)
    expect(err.isNotFound).toBe(false)

    expect(errorText(err)).toBe('Invalid task (title too long)')
    expect(errorDetail(err)).toBe('validation_error · request req-123')

    const duplicateReason = new ApiError({
      status: 400,
      code: 'bad_request',
      message: 'Invalid task: title too long',
      details: { reason: 'title too long' },
    })
    expect(errorText(duplicateReason)).toBe('Invalid task: title too long')
  })

  test('falls back to http_<status> when the payload is missing or not JSON', async () => {
    installFetch(() => Promise.resolve(new Response('upstream exploded', { status: 503 })))
    const caught = await captureError(() => apiGet('/v1/stats'))
    const err = caught as ApiError
    expect(err).toBeInstanceOf(ApiError)
    expect(err.status).toBe(503)
    expect(err.code).toBe('http_503')
    expect(err.message).toBe('Request failed with status 503')
    expect(err.details).toBeUndefined()
    expect(err.retryable).toBe(false)
    expect(err.requestId).toBeUndefined()
    expect(err.network).toBe(false)
    expect(errorDetail(err)).toBe('http_503')
    expect(errorText(err)).toBe('Request failed with status 503')
  })

  test('non-JSON success bodies resolve to undefined', async () => {
    installFetch(() => Promise.resolve(new Response('plain text', { status: 200 })))
    expect(await apiGet('/v1/raw')).toBeUndefined()
  })

  test('401 invokes the unauthorized handler unless handleUnauthorized is false', async () => {
    const unauthorized = { error: { code: 'unauthenticated', message: 'Sign in required' } }
    installFetch(() => Promise.resolve(json(unauthorized, 401)))

    const defaultErr = (await captureError(() => apiGet('/v1/projects'))) as ApiError
    expect(defaultErr.status).toBe(401)
    expect(defaultErr.code).toBe('unauthenticated')
    expect(unauthorizedCalls).toBe(1)

    const silentErr = (await captureError(() =>
      apiRequest('/v1/session', { method: 'GET', handleUnauthorized: false }),
    )) as ApiError
    expect(silentErr.status).toBe(401)
    expect(unauthorizedCalls).toBe(1)

    const optOutErr = (await captureError(() =>
      apiRequest('/v1/session', { method: 'POST', body: { token: 'bad' }, handleUnauthorized: false }),
    )) as ApiError
    expect(optOutErr.status).toBe(401)
    expect(unauthorizedCalls).toBe(1)
  })

  test('network failures become retryable network_error ApiErrors', async () => {
    installFetch(() => Promise.reject(new TypeError('connection refused')))
    const caught = await captureError(() => apiGet('/v1/projects'))
    expect(caught).toBeInstanceOf(ApiError)
    const err = caught as ApiError
    expect(err.status).toBe(0)
    expect(err.code).toBe('network_error')
    expect(err.network).toBe(true)
    expect(err.retryable).toBe(true)
    expect(err.message).toBe('Could not reach the Corvo server. Check that it is running and try again.')
    expect(errorText(err)).toBe(err.message)
    expect(errorDetail(err)).toBe('network_error')
  })

  test('error helpers handle non-ApiError values and 404 detection', () => {
    expect(errorText(new Error('plain error'))).toBe('plain error')
    expect(errorText('string error')).toBe('string error')
    expect(errorText('', 'fallback')).toBe('fallback')
    expect(errorText(null, 'fallback')).toBe('fallback')
    expect(errorDetail(new Error('x'))).toBeUndefined()
    expect(errorDetail('x')).toBeUndefined()

    const notFound = new ApiError({ status: 404, code: 'http_404', message: 'missing' })
    expect(notFound.isNotFound).toBe(true)
    const notFoundByCode = new ApiError({ status: 400, code: 'not_found', message: 'missing' })
    expect(notFoundByCode.isNotFound).toBe(true)
    const retryableDefault = new ApiError({ status: 500, code: 'internal', message: 'boom' })
    expect(retryableDefault.retryable).toBe(false)
    expect(retryableDefault.network).toBe(false)
  })
})
