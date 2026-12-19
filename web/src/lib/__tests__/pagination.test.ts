import { describe, expect, test } from 'bun:test'
import {
  appendPage,
  collectPaginated,
  DEFAULT_PAGE_SIZE,
  nextPageOffset,
  normalizeListPage,
} from '../pagination'

describe('normalizeListPage', () => {
  test('keeps valid pagination metadata', () => {
    expect(normalizeListPage({ limit: 200, offset: 200, truncated: true, next_offset: 400 })).toEqual({
      limit: 200,
      offset: 200,
      truncated: true,
      next_offset: 400,
    })
    expect(normalizeListPage({ limit: 25, offset: 0, truncated: false })).toEqual({
      limit: 25,
      offset: 0,
      truncated: false,
    })
  })

  test('falls back to defaults for missing or malformed metadata', () => {
    expect(normalizeListPage(undefined)).toEqual({
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
      truncated: false,
    })
    expect(normalizeListPage({ limit: 0, offset: -5, truncated: false, next_offset: 200 })).toEqual({
      limit: DEFAULT_PAGE_SIZE,
      offset: 0,
      truncated: false,
    })
  })

  test('ignores next_offset when the page is not truncated or the offset is invalid', () => {
    expect(normalizeListPage({ limit: 200, offset: 0, truncated: true, next_offset: 200 }).next_offset).toBe(200)
    expect(normalizeListPage({ limit: 200, offset: 0, truncated: false, next_offset: 200 }).next_offset).toBeUndefined()
    expect(normalizeListPage({ limit: 200, offset: 0, truncated: true, next_offset: -1 }).next_offset).toBeUndefined()
    expect(normalizeListPage({ limit: 200, offset: 0, truncated: true, next_offset: 1.5 }).next_offset).toBeUndefined()
  })
})

describe('nextPageOffset', () => {
  test('returns the next offset only for truncated pages with a valid offset', () => {
    expect(nextPageOffset({ truncated: true, next_offset: 200 })).toBe(200)
    expect(nextPageOffset({ truncated: true, next_offset: 0 })).toBe(0)
    expect(nextPageOffset({ truncated: false, next_offset: 200 })).toBeUndefined()
    expect(nextPageOffset({ truncated: true })).toBeUndefined()
    expect(nextPageOffset({ truncated: true, next_offset: -1 })).toBeUndefined()
    expect(nextPageOffset({ truncated: true, next_offset: 1.5 })).toBeUndefined()
    expect(nextPageOffset(null)).toBeUndefined()
  })
})

describe('appendPage', () => {
  test('concatenates pages without duplicating existing or incoming keys', () => {
    const existing = [
      { id: 'a', title: 'first' },
      { id: 'b', title: 'second' },
    ]
    const incoming = [
      { id: 'b', title: 'duplicate of existing' },
      { id: 'c', title: 'third' },
      { id: 'c', title: 'duplicate inside incoming' },
      { id: 'd', title: 'fourth' },
    ]

    const merged = appendPage(existing, incoming, (item) => item.id)

    expect(merged).toEqual([
      { id: 'a', title: 'first' },
      { id: 'b', title: 'second' },
      { id: 'c', title: 'third' },
      { id: 'd', title: 'fourth' },
    ])
    expect(existing).toHaveLength(2)
  })

  test('handles empty inputs and deduplicates duplicates within existing input', () => {
    const incoming = [{ id: 'x' }, { id: 'y' }]
    expect(appendPage([], incoming, (item) => item.id)).toEqual(incoming)
    expect(appendPage(incoming, [], (item) => item.id)).toEqual(incoming)
    expect(appendPage([{ id: 'x' }, { id: 'x' }], [{ id: 'y' }], (item) => item.id)).toEqual([
      { id: 'x' },
      { id: 'y' },
    ])
  })
})

describe('collectPaginated', () => {
  test('fetches every truncated page using next_offset and deduplicates items', async () => {
    const offsets: number[] = []
    const items = await collectPaginated<{ id: string }>(
      async (offset) => {
        offsets.push(offset)
        if (offset === 0) {
          return { items: [{ id: 'a' }, { id: 'b' }], page: { limit: 2, offset: 0, truncated: true, next_offset: 2 } }
        }
        return { items: [{ id: 'b' }, { id: 'c' }], page: { limit: 2, offset: 2, truncated: false } }
      },
      (item) => item.id,
    )
    expect(offsets).toEqual([0, 2])
    expect(items).toEqual([{ id: 'a' }, { id: 'b' }, { id: 'c' }])
  })

  test('returns a single page when not truncated and rejects truncated pages without a valid next offset', async () => {
    const single = await collectPaginated<{ id: string }>(
      async () => ({ items: [{ id: 'only' }], page: { limit: 200, offset: 0, truncated: false } }),
      (item) => item.id,
    )
    expect(single).toEqual([{ id: 'only' }])

    let failure: unknown
    try {
      await collectPaginated<{ id: string }>(
        async () => ({ items: [], page: { limit: 200, offset: 0, truncated: true } }),
        (item) => item.id,
      )
    } catch (err) {
      failure = err
    }
    expect(failure instanceof Error && failure.message.includes('next_offset')).toBe(true)
  })
})
