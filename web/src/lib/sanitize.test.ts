import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  RICH_TEXT_ATTRS,
  RICH_TEXT_ELEMENTS,
  safeSetHTML,
  stripHtmlFallback,
  stripHtmlToText,
} from './sanitize'

describe('stripHtmlToText hardening', () => {
  it('leaves no tags for nested/obfuscated input', () => {
    expect(stripHtmlToText('<scr<script>ipt>alert(1)</scr</script>ipt>')).not.toContain('<')
  })

  it('drops script/style content and spaces blocks', () => {
    expect(stripHtmlToText('<p>a</p><script>evil()</script><style>x{}</style><p>b<br>c</p>')).toBe(
      'a b c',
    )
  })

  it('fallback repeats stripping until stable and removes stray <', () => {
    expect(stripHtmlFallback('<scr<script>ipt>alert(1)')).not.toContain('<')
    expect(stripHtmlFallback('x <<b>b> y <')).not.toContain('<')
    expect(stripHtmlFallback('<p>a</p><script>evil()</script><p>b</p>')).toBe('a b')
  })
})

describe('safeSetHTML', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    Reflect.deleteProperty(Element.prototype, 'setHTML')
  })

  it('sanitizes XSS payloads and preserves allowed rich-text HTML via DOMPurify fallback', async () => {
    expect('setHTML' in Element.prototype).toBe(false)

    const el = document.createElement('div')

    await safeSetHTML(el, '<script>alert(1)</script><p>Safe</p>')
    expect(el.querySelector('script')).toBeNull()
    expect(el.innerHTML).toBe('<p>Safe</p>')

    await safeSetHTML(el, '<img src=x onerror=alert(1)>')
    expect(el.querySelector('img')).toBeNull()
    expect(el.innerHTML).toBe('')

    await safeSetHTML(el, '<a href="javascript:alert(1)">x</a>')
    const link = el.querySelector('a')
    expect(link).not.toBeNull()
    expect(link?.getAttribute('href')).toBeNull()
    expect(link?.textContent).toBe('x')

    await safeSetHTML(el, '<p onclick="bad()" style="color:red">hi</p>')
    const p = el.querySelector('p')
    expect(p).not.toBeNull()
    expect(p?.getAttribute('onclick')).toBeNull()
    expect(p?.getAttribute('style')).toBeNull()
    expect(p?.textContent).toBe('hi')

    await safeSetHTML(
      el,
      '<p><strong>Bold</strong> and <em>italic</em> <a href="https://example.com" rel="noopener noreferrer" target="_blank">link</a></p>',
    )
    expect(el.innerHTML).toBe(
      '<p><strong>Bold</strong> and <em>italic</em> <a href="https://example.com" rel="noopener noreferrer" target="_blank">link</a></p>',
    )
  })

  it('uses native Element.prototype.setHTML with strict sanitizer config when available', async () => {
    const setHTMLMock = vi.fn(function (this: HTMLElement, html: string) {
      this.textContent = html
    })
    Object.defineProperty(Element.prototype, 'setHTML', {
      configurable: true,
      writable: true,
      value: setHTMLMock,
    })

    const el = document.createElement('div')
    const payload = '<p><strong>Bold</strong> and <em>italic</em></p>'
    await safeSetHTML(el, payload)

    expect(setHTMLMock).toHaveBeenCalledTimes(1)
    expect(setHTMLMock).toHaveBeenCalledWith(payload, {
      sanitizer: {
        elements: [...RICH_TEXT_ELEMENTS],
        attributes: [...RICH_TEXT_ATTRS],
      },
    })
  })
})

describe('stripHtmlToText', () => {
  it('converts rich HTML to a single-line plain-text preview without executing scripts', () => {
    expect(stripHtmlToText('')).toBe('')
    expect(stripHtmlToText('<p><strong>Bold</strong> and <em>italic</em></p>')).toBe(
      'Bold and italic',
    )
    expect(
      stripHtmlToText('<h1>Title</h1><p>First<br>Second</p><ul><li>One</li><li>Two</li></ul>'),
    ).toBe('Title First Second One Two')
    expect(stripHtmlToText('<script>alert(1)</script><p>Hello &amp; welcome</p>')).toBe(
      'Hello & welcome',
    )
  })

  it('falls back cleanly when DOMParser is unavailable', () => {
    const originalDOMParser = globalThis.DOMParser
    vi.stubGlobal('DOMParser', undefined)
    try {
      expect(
        stripHtmlToText('<script>alert(1)</script><p>Line 1</p><p>Line &lt;2&gt; &amp; 3</p>'),
      ).toBe('Line 1 Line <2> & 3')
    } finally {
      vi.stubGlobal('DOMParser', originalDOMParser)
    }
  })
})
