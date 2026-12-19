import type { ListPage } from './types'

export const DEFAULT_PAGE_SIZE = 200

// Normalize the optional pagination metadata returned by list endpoints. Older
// servers may omit it; in that case the response is treated as a complete page.
export function normalizeListPage(page: Partial<ListPage> | null | undefined): ListPage {
  const truncated = page?.truncated === true
  const rawNext = page?.next_offset
  const next_offset =
    truncated && typeof rawNext === 'number' && Number.isInteger(rawNext) && rawNext >= 0
      ? rawNext
      : undefined
  const normalized: ListPage = {
    limit: typeof page?.limit === 'number' && page.limit > 0 ? Math.floor(page.limit) : DEFAULT_PAGE_SIZE,
    offset: typeof page?.offset === 'number' && page.offset >= 0 ? Math.floor(page.offset) : 0,
    truncated,
  }
  if (next_offset !== undefined) normalized.next_offset = next_offset
  return normalized
}

export function nextPageOffset(page: Partial<ListPage> | null | undefined): number | undefined {
  if (page?.truncated !== true) return undefined
  const next = page.next_offset
  return typeof next === 'number' && Number.isInteger(next) && next >= 0 ? next : undefined
}

// Concatenate a page onto an already loaded list, skipping duplicate keys while
// preserving order. Inputs are not mutated.
export function appendPage<T>(
  existing: readonly T[],
  incoming: readonly T[],
  keyOf: (item: T) => string,
): T[] {
  const seen = new Set<string>()
  const out: T[] = []
  for (const item of existing) {
    const key = keyOf(item)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(item)
  }
  for (const item of incoming) {
    const key = keyOf(item)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(item)
  }
  return out
}

// Fetch every page of a list endpoint and concatenate items without
// duplicates. A truncated page without a valid forward next_offset is treated
// as an error rather than silently returning an incomplete list.
export async function collectPaginated<T>(
  fetchPage: (offset: number) => Promise<{ items: T[]; page?: Partial<ListPage> | null }>,
  keyOf: (item: T) => string,
  maxPages = 10000,
): Promise<T[]> {
  let items: T[] = []
  let offset = 0
  for (let pages = 0; pages < maxPages; pages++) {
    const result = await fetchPage(offset)
    items = appendPage(items, result.items ?? [], keyOf)
    if (result.page?.truncated !== true) return items
    const next = nextPageOffset(result.page)
    if (next === undefined || next <= offset) {
      throw new Error('Pagination response is truncated without a valid next_offset')
    }
    offset = next
  }
  throw new Error('Pagination exceeded maximum page count')
}
