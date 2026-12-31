import createDOMPurify from 'dompurify'
import { marked } from 'marked'

let purifier: ReturnType<typeof createDOMPurify> | null = null

function getPurifier() {
  if (typeof window === 'undefined') return null
  if (!purifier) purifier = createDOMPurify(window)
  return purifier
}

/**
 * Renders GFM markdown to sanitized HTML. Raw HTML in the source is escaped, so
 * only markdown-generated tags reach the DOM, then DOMPurify sanitizes them.
 */
export function renderMarkdown(source: string | null | undefined): string {
  const normalized = (source ?? '')
    .replace(/\r\n?/g, '\n')
    .replace(/[\u2028\u2029]/g, '\n')
  if (!normalized.trim()) return ''
  const html = marked.parse(normalized, { async: false, gfm: true, breaks: true }) as string
  const purify = getPurifier()
  if (purify) {
    return purify.sanitize(html, { USE_PROFILES: { html: true } })
  }
  // Non-browser fallback (tests/SSR): drop script tags and inline handlers.
  return html
    .replace(/<script[\s\S]*?<\/script>/gi, '')
    .replace(/\son\w+\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi, '')
}
