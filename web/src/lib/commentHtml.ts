import type { DOMPurify } from 'dompurify'

/** The elements a comment may show; the server keeps no others either. */
export const COMMENT_ELEMENTS = [
  'p',
  'br',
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
  'a',
  'span',
] as const

export const COMMENT_ATTRS = ['href', 'rel', 'target', 'data-type', 'data-id'] as const

let purifier: Promise<DOMPurify> | null = null

/**
 * A DOMPurify instance of its own, so its hooks touch nothing else: links
 * open in a new tab without the opener, and a span stays only as a mention.
 */
function commentPurifier(): Promise<DOMPurify> {
  purifier ??= import('dompurify').then((m) => {
    const factory = ((m.default as DOMPurify | undefined) ??
      (m as unknown as DOMPurify)) as DOMPurify
    const instance = factory(window)
    // DOMPurify decides data attributes as a group: they are allowed, and
    // every one but the two a mention needs is dropped here.
    instance.addHook('uponSanitizeAttribute', (_node, data) => {
      if (data.attrName.startsWith('data-') && !COMMENT_ATTRS.includes(data.attrName as never)) {
        data.keepAttr = false
      }
    })
    instance.addHook('afterSanitizeAttributes', (node) => {
      if (node.tagName === 'A') {
        if (node.hasAttribute('href')) {
          node.setAttribute('target', '_blank')
          node.setAttribute('rel', 'noopener noreferrer nofollow')
        }
      } else if (node.tagName === 'SPAN') {
        const id = node.getAttribute('data-id') ?? ''
        if (node.getAttribute('data-type') !== 'mention' || !/^[0-9a-f-]{36}$/i.test(id)) {
          node.removeAttribute('data-type')
          node.removeAttribute('data-id')
        }
      } else {
        node.removeAttribute('data-type')
        node.removeAttribute('data-id')
      }
    })
    return instance
  })
  return purifier
}

/**
 * Sanitises a comment's HTML for display. The server sanitised it already;
 * this keeps a page safe even from a server that did not.
 */
export async function sanitizeComment(html: string): Promise<string> {
  const purify = await commentPurifier()
  return purify.sanitize(html, {
    ALLOWED_TAGS: [...COMMENT_ELEMENTS, '#text'],
    ALLOWED_ATTR: [...COMMENT_ATTRS],
    ALLOWED_URI_REGEXP: /^(?:https?:|mailto:)/i,
    ALLOW_ARIA_ATTR: false,
    ALLOW_DATA_ATTR: true,
    KEEP_CONTENT: true,
    FORBID_CONTENTS: ['script', 'style', 'template', 'noscript', 'iframe', 'svg', 'math'],
  })
}
