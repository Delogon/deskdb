import { formatExactNumber, numberLocale } from './numbers.ts'
import type { GridColumn, SelectOption } from './types.ts'

/** Reads exact NUL-marked numbers (from web/src/lib/api/exact.ts) without losing digits. */
export function displayNumberText(value: unknown): string {
  if (typeof value === 'string') {
    return value.charCodeAt(0) === 0 ? value.slice(1) : value
  }
  if (typeof value === 'number') {
    return String(value)
  }
  return ''
}

export function getSelectOptions(options: unknown): SelectOption[] {
  const raw =
    options && typeof options === 'object' && 'options' in options ? options.options : null
  if (!Array.isArray(raw)) {
    return []
  }
  return raw.filter(
    (item): item is SelectOption =>
      typeof item === 'object' &&
      item !== null &&
      typeof (item as SelectOption).id === 'string' &&
      typeof (item as SelectOption).name === 'string',
  )
}

export const HTML_ENTITIES: Record<string, string> = {
  '&amp;': '&',
  '&lt;': '<',
  '&gt;': '>',
  '&quot;': '"',
  '&#39;': "'",
  '&apos;': "'",
  '&nbsp;': ' ',
}

/** Removes tags until the string is stable, then drops any stray '<'. */
export function stripTagsRepeatedly(input: string): string {
  let prev: string
  let out = input
  do {
    prev = out
    out = out.replace(/<[^>]*>/g, '')
  } while (out !== prev)
  return out.replaceAll('<', '')
}

/** Converts HTML to plain text using an inert parsed document (no scripts, no loads). */
export function stripHtmlToPlainText(html: string): string {
  if (typeof DOMParser !== 'undefined') {
    const doc = new DOMParser().parseFromString(html, 'text/html')
    for (const el of Array.from(doc.querySelectorAll('script, style, noscript, template'))) {
      el.remove()
    }
    for (const el of Array.from(
      doc.querySelectorAll('br, p, div, li, blockquote, pre, h1, h2, h3, h4, h5, h6, hr, tr'),
    )) {
      el.after(' ')
    }
    return (doc.body?.textContent ?? '').replace(/\s+/g, ' ').trim()
  }
  return stripTagsRepeatedly(html.replace(/<\s*(?:br|\/p|\/div|\/li|\/h[1-6]|\/tr)\b[^>]*>/gi, ' '))
    .replace(/&(?:amp|lt|gt|quot|#39|apos|nbsp);/gi, (match) => {
      return HTML_ENTITIES[match.toLowerCase()] ?? match
    })
    .replace(/\s+/g, ' ')
    .trim()
}

export function toSafeHttpUrl(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.href
    }
    return null
  } catch {
    return null
  }
}

export function toTelHref(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  const sanitized = trimmed.replace(/[^\d+*#,;]/g, '')
  return /\d/.test(sanitized) ? `tel:${sanitized}` : null
}

export function toMailtoHref(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed || !/^[^\s<>@]+@[^\s<>@]+$/.test(trimmed)) return null
  return `mailto:${trimmed}`
}

export function getUserInitials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return '?'
  const first = parts[0]
  if (!first) return '?'
  if (parts.length === 1) return first.slice(0, 2).toUpperCase()
  const last = parts[parts.length - 1]
  return `${first[0] ?? ''}${last?.[0] ?? ''}`.toUpperCase() || '?'
}

export function formatFallbackUserId(userId: string): string {
  return userId.length > 12 ? `${userId.slice(0, 8)}…` : userId
}

export function formatNumberValue(value: unknown, options?: Record<string, unknown>): string {
  const text = displayNumberText(value)
  if (!text) return ''
  const format = typeof options?.format === 'string' ? options.format : 'integer'
  const currency = typeof options?.currency === 'string' ? options.currency : undefined
  const locale = numberLocale()
  // Keep large/high-precision numbers exact rather than passing through Intl float formatting.
  if (typeof value === 'string' && value.charCodeAt(0) === 0) {
    const exact = formatExactNumber(text, locale)
    if (format === 'percent') return `${exact}%`
    if (format === 'currency' && currency) return `${currency} ${exact}`
    return exact
  }
  const num = Number(text)
  if (!Number.isFinite(num)) return text
  const precision = typeof options?.precision === 'number' ? options.precision : 0
  try {
    if (format === 'currency' && currency) {
      return new Intl.NumberFormat(locale, {
        style: 'currency',
        currency,
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)
    }
    if (format === 'percent') {
      return `${new Intl.NumberFormat(locale, {
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)}%`
    }
    if (format === 'decimal') {
      return new Intl.NumberFormat(locale, {
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)
    }
    return new Intl.NumberFormat(locale, { maximumFractionDigits: 0 }).format(num)
  } catch {
    return text
  }
}

export function formatDateTime(value: unknown, includeTime: boolean): string {
  if (typeof value !== 'string' || !value) return ''
  if (!includeTime) return value
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return value
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(parsed)
}

/**
 * Whether a formula column yields numbers: its cells then display, copy and
 * paste as numbers rather than as text. One place decides, for the display
 * plugin and for the clipboard.
 */
export function isNumericFormula(column: Pick<GridColumn, 'options'>): boolean {
  return column.options?.resultType === 'number'
}
