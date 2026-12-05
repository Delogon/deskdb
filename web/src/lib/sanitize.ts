import type { DOMPurify } from 'dompurify'

export const RICH_TEXT_ELEMENTS = [
  'p',
  'br',
  'hr',
  'strong',
  'b',
  'em',
  'i',
  'u',
  's',
  'code',
  'pre',
  'blockquote',
  'ul',
  'ol',
  'li',
  'h1',
  'h2',
  'h3',
  'a',
] as const

export const RICH_TEXT_ATTRS = ['href', 'rel', 'target'] as const

type ElementWithSanitizer = HTMLElement & {
  setHTML: (html: string, options?: unknown) => void
}

let domPurifyPromise: Promise<DOMPurify> | null = null

/**
 * Safely renders untrusted rich-text HTML into `el` using the native Sanitizer
 * API (`Element.prototype.setHTML`) when available, falling back to a lazily
 * loaded DOMPurify instance with a strict element/attribute allow-list.
 */
export async function safeSetHTML(el: HTMLElement, html: string): Promise<void> {
  if ('setHTML' in Element.prototype) {
    ;(el as ElementWithSanitizer).setHTML(html, {
      sanitizer: {
        elements: [...RICH_TEXT_ELEMENTS],
        attributes: [...RICH_TEXT_ATTRS],
      },
    })
    return
  }

  domPurifyPromise ??= import('dompurify').then(
    (m) => (m.default as DOMPurify | undefined) ?? (m as unknown as DOMPurify),
  )
  const DOMPurifyInstance = await domPurifyPromise
  el.innerHTML = DOMPurifyInstance.sanitize(html, {
    ALLOWED_TAGS: [...RICH_TEXT_ELEMENTS, '#text'],
    ALLOWED_ATTR: [...RICH_TEXT_ATTRS],
    ALLOW_ARIA_ATTR: false,
    ALLOW_DATA_ATTR: false,
    KEEP_CONTENT: false,
  })
}

const BLOCK_TAGS = new Set([
  'p',
  'div',
  'li',
  'blockquote',
  'pre',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'hr',
  'tr',
])

const IGNORED_TAGS = new Set(['script', 'style', 'noscript', 'template'])

const NAMED_ENTITIES: Record<string, string> = {
  nbsp: ' ',
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
}

function collectText(node: Node, out: string[]): void {
  if (node.nodeType === 3) {
    out.push(node.nodeValue ?? '')
    return
  }
  if (node.nodeType !== 1) return

  const tag = (node as Element).tagName.toLowerCase()
  if (IGNORED_TAGS.has(tag)) return
  if (tag === 'br') {
    out.push(' ')
    return
  }

  const isBlock = BLOCK_TAGS.has(tag)
  if (isBlock) out.push(' ')
  for (const child of node.childNodes) {
    collectText(child, out)
  }
  if (isBlock) out.push(' ')
}

function decodeBasicEntities(input: string): string {
  return input.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (match, entity: string) => {
    const lower = entity.toLowerCase()
    if (lower.startsWith('#x')) {
      const code = Number.parseInt(lower.slice(2), 16)
      return Number.isNaN(code) ? match : String.fromCodePoint(code)
    }
    if (lower.startsWith('#')) {
      const code = Number.parseInt(lower.slice(1), 10)
      return Number.isNaN(code) ? match : String.fromCodePoint(code)
    }
    return NAMED_ENTITIES[lower] ?? match
  })
}

/** Non-DOM fallback, only used when DOMParser is unavailable. */
export function stripHtmlFallback(html: string): string {
  const withoutIgnored = html.replace(
    /<(script|style|noscript|template)\b[^>]*>[\s\S]*?<\/\1>/gi,
    ' ',
  )
  const withBlockSpaces = withoutIgnored.replace(
    /<\/?(?:p|div|li|blockquote|pre|h[1-6]|hr|br|tr)\b[^>]*>/gi,
    ' ',
  )
  // Repeat until stable so nested/obfuscated tags like `<scr<script>ipt>` cannot
  // reassemble, then drop any remaining '<'.
  let withoutTags = withBlockSpaces
  let previous: string
  do {
    previous = withoutTags
    withoutTags = withoutTags.replace(/<[^>]*>/g, '')
  } while (withoutTags !== previous)
  withoutTags = withoutTags.replaceAll('<', '')
  return decodeBasicEntities(withoutTags).replace(/\s+/g, ' ').trim()
}

/**
 * Converts rich-text HTML into a clean single-line plain-text preview for grid
 * cells without inserting untrusted markup into the live DOM.
 */
export function stripHtmlToText(html: string): string {
  if (!html) return ''

  if (typeof DOMParser !== 'undefined') {
    const doc = new DOMParser().parseFromString(html, 'text/html')
    const out: string[] = []
    if (doc.body) {
      collectText(doc.body, out)
    }
    return out.join('').replace(/\s+/g, ' ').trim()
  }

  return stripHtmlFallback(html)
}
