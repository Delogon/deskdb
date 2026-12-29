// @vitest-environment jsdom
import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Markdown, safeHref } from './pageMarkdown'

const html = (source: string) => render(<Markdown source={source} />).container

describe('the Markdown of a text block', () => {
  it('knows paragraphs, emphasis, lists and links', () => {
    const page = html(
      'One *two* **three** _four_\n\n- a\n- [b](https://example.org/x)\n\n3. c\n4. d',
    )
    expect(page.querySelector('em')?.textContent).toBe('two')
    expect(page.querySelector('strong')?.textContent).toBe('three')
    expect(page.querySelectorAll('ul li')).toHaveLength(2)
    expect(page.querySelector('ol')?.getAttribute('start')).toBe('3')
    const link = page.querySelector('a')
    expect(link?.getAttribute('href')).toBe('https://example.org/x')
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer')
  })

  it('leaves names_with_underscores and stars alone', () => {
    expect(html('the_field_name costs 2 * 3 * 4').querySelector('em')).toBeNull()
  })

  it('shows HTML as text and knows no images', () => {
    const page = html('<img src=x onerror=alert(1)><script>x</script> ![alt](https://e.org/a.png)')
    expect(page.querySelector('img, script')).toBeNull()
    expect(page.textContent).toContain('<script>x</script>')
    expect(page.textContent).toContain('alt')
    expect(page.textContent).not.toContain('a.png')
  })

  it.each([
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    'data:text/html,x',
    'vbscript:x',
    '//evil.example',
    '/\\evil.example',
    '/\t/evil.example',
    'mailto:a@example.org',
    'https://user:pw@example.org',
    'relative/path',
  ])('refuses the link %j', (url) => {
    expect(safeHref(url)).toBeUndefined()
    expect(html(`[x](${url})`).querySelector('a')).toBeNull()
  })

  it('takes a path in the app', () => {
    expect(html('[x](/bases/1)').querySelector('a')?.getAttribute('href')).toBe('/bases/1')
  })

  it('stays fast on a text made to be slow', () => {
    const start = performance.now()
    html(`${'[*_('.repeat(2500)}`)
    expect(performance.now() - start).toBeLessThan(3000)
  })
})
