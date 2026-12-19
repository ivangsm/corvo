import { describe, expect, test } from 'bun:test'
import {
  appendPage,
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
