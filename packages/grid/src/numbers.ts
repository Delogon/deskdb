// How numbers are read from text and written for a person. One place decides,
// so a typed value, a paste, a filter and a cell agree. The rules are in
// docs/guide/tables-and-fields.md under "Typing and pasting numbers".

/** An exact decimal: coefficient × 10^-scale. Never passed through a float. */
export type Decimal = { coefficient: bigint; scale: number }

export interface NumberReading {
  /** The locale the person writes in. Defaults to numberLocale(). */
  locale?: string
  /**
   * The text is in machine form, "1234.5", such as a copy made by DeskDB.
   * The locale's form is read only when the machine form does not fit.
   */
  plain?: boolean
}

function separators(locale: string | undefined): { group: string; decimal: string } {
  const parts = new Intl.NumberFormat(locale).formatToParts(1234567.5)
  return {
    group: parts.find((part) => part.type === 'group')?.value ?? ',',
    decimal: parts.find((part) => part.type === 'decimal')?.value ?? '.',
  }
}

/** Whether the locale groups digits by three, which is what reading assumes. */
function groupsByThree(locale: string): boolean {
  const groups = new Intl.NumberFormat(locale)
    .formatToParts(1234567)
    .flatMap((part) => (part.type === 'integer' ? [part.value.length] : []))
  return groups.join() === '1,3,3'
}

/**
 * The locale numbers are shown and typed in: the language of the page, with
 * the browser's region for it (de-CH, say). Undefined, the runtime's own
 * default, when the page names no language.
 */
export function numberLocale(): string | undefined {
  if (typeof document === 'undefined') return undefined
  const language = document.documentElement.lang
  if (!language) return undefined
  const regional = navigator.languages?.find(
    (tag) => tag.toLowerCase().split('-')[0] === language.toLowerCase(),
  )
  return regional && groupsByThree(regional) ? regional : language
}

export function readPlainDecimal(text: string): Decimal | null {
  const match = /^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(text)
  if (!match) return null
  const digits = (match[2] ?? '') + (match[3] ?? '')
  const exponent = Number(match[4] ?? 0)
  if (digits.length === 0 || digits.length > 120 || Math.abs(exponent) > 120) return null
  return {
    coefficient: BigInt((match[1] === '-' ? '-' : '') + digits),
    scale: (match[3]?.length ?? 0) - exponent,
  }
}

const escaped = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

/**
 * The locale's way of writing a number. A group separator counts only where
 * it cuts the digits into threes after a first group that does not start with
 * 0, so that "0.5" and "1.5" are not grouped numbers in German.
 */
function readLocalDecimal(text: string, locale: string | undefined): Decimal | null {
  const { group, decimal } = separators(locale)
  // A space or an apostrophe as the group separator has several spellings.
  const groupPattern = /\s/.test(group) ? '\\s' : /['’]/.test(group) ? "['’]" : escaped(group)
  const match = new RegExp(
    `^([+-]?)(\\d*|[1-9]\\d{0,2}(?:${groupPattern}\\d{3})+)(?:${escaped(decimal)}(\\d*))?$`,
  ).exec(text)
  if (!match) return null
  const whole = (match[2] ?? '').replace(/\D/g, '')
  return readPlainDecimal(`${match[1]}${whole}.${match[3] ?? ''}`)
}

/** The written forms of a currency: its code and the locale's symbols. */
function currencyWords(currency: string, locale: string | undefined): string[] {
  const words = [currency]
  for (const currencyDisplay of ['symbol', 'narrowSymbol'] as const) {
    try {
      const word = new Intl.NumberFormat(locale, {
        style: 'currency',
        currency,
        currencyDisplay,
      })
        .formatToParts(1)
        .find((part) => part.type === 'currency')?.value
      if (word) words.push(word)
    } catch {
      // Not a currency Intl knows: only its code is accepted.
    }
  }
  return words.sort((a, b) => b.length - a.length)
}

/**
 * Takes off what the field's own format shows around the number: "%" of a
 * percent field, the currency of a currency field. Anything else stays and
 * makes the text no number.
 */
function bareNumber(
  text: string,
  options: Record<string, unknown> | undefined,
  locale: string | undefined,
): string {
  let rest = text.trim().replaceAll('−', '-')
  if (options?.format === 'percent') rest = rest.replace(/\s*%$/, '')
  if (options?.format === 'currency' && typeof options.currency === 'string') {
    for (const word of currencyWords(options.currency, locale)) {
      const pattern = escaped(word)
      const stripped = rest
        .replace(new RegExp(`^([+-]?)\\s*${pattern}\\s*`, 'i'), '$1')
        .replace(new RegExp(`\\s*${pattern}$`, 'i'), '')
      if (stripped !== rest) return stripped
    }
  }
  return rest
}

/** Reads the number a text means, exactly, or null when it is none. */
export function readDecimal(
  text: string,
  options?: Record<string, unknown>,
  reading: NumberReading = {},
): Decimal | null {
  const locale = reading.locale ?? numberLocale()
  const bare = bareNumber(text, options, locale)
  return reading.plain
    ? (readPlainDecimal(bare) ?? readLocalDecimal(bare, locale))
    : (readLocalDecimal(bare, locale) ?? readPlainDecimal(bare))
}

/**
 * How to read a pasted column of numbers. A column that holds a number only
 * the machine form explains ("0.5" in German), and none that only the locale
 * explains ("0,5"), is machine data throughout: its "1.125" is not 1125.
 */
export function columnIsPlain(
  texts: readonly string[],
  options?: Record<string, unknown>,
  locale = numberLocale(),
): boolean {
  let onlyPlain = false
  for (const text of texts) {
    const bare = bareNumber(text, options, locale)
    const plain = readPlainDecimal(bare)
    const local = readLocalDecimal(bare, locale)
    if (local && !plain) return false
    if (plain && !local) onlyPlain = true
  }
  return onlyPlain
}

/**
 * An exact number as the person reads it: grouped, with the locale's decimal
 * separator, every digit kept.
 */
export function formatExactNumber(
  text: string,
  locale = numberLocale(),
  grouping: 'auto' | 'min2' = 'auto',
): string {
  const match = /^(-?)(\d+)(?:\.(\d+))?$/.exec(text)
  if (!match) return text
  const { decimal } = separators(locale)
  const whole = new Intl.NumberFormat(locale, { useGrouping: grouping }).format(
    BigInt(match[2] ?? '0'),
  )
  return `${match[1]}${whole}${match[3] ? decimal + match[3] : ''}`
}

/**
 * A machine number as an input shows it for editing: the locale's decimal
 * separator and no grouping, so reading it back gives the same number.
 */
export function inputNumberText(text: string, locale = numberLocale()): string {
  return /^-?\d+\.\d+(?:[eE][+-]?\d+)?$/.test(text)
    ? text.replace('.', separators(locale).decimal)
    : text
}
