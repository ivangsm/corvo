import { describe, expect, test } from 'bun:test'
import { renderMarkdown } from '../markdown'

describe('renderMarkdown', () => {
  test('renders GFM blocks and inline formatting', () => {
    const html = renderMarkdown('# Title\n\n**bold** and *italic* and `code`\n\n- one\n- two\n\n| A | B |\n| - | - |\n| 1 | 2 |')
    expect(html).toContain('<h1>Title</h1>')
    expect(html).toContain('<strong>bold</strong>')
    expect(html).toContain('<em>italic</em>')
    expect(html).toContain('<code>code</code>')
    expect(html).toContain('<li>one</li>')
    expect(html).toContain('<table>')
  })

  test('escapes raw HTML and normalizes unicode line separators', () => {
    const html = renderMarkdown('line 1\u2028line 2\n\n<script>alert(1)</script>')
    expect(html).toContain('line 1<br>line 2')
    expect(html).not.toContain('<script>')
    expect(html).not.toContain('alert(')
  })

  test('empty input renders empty string', () => {
    expect(renderMarkdown('')).toBe('')
    expect(renderMarkdown(null)).toBe('')
  })
})
