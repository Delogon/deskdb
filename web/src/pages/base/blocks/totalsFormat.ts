import { numberToText } from '../../../lib/api/exact'
import { formatNumber } from '../../../lib/i18n'

/** A number with more digits than a float holds arrives as marked text (lib/api/exact). */
export type Exact = number | string

/** The float nearest to a number, for comparing and for drawing. */
export const approximate = (value: Exact): number => Number(numberToText(value))

/** The options of a number field that say how its numbers are written. */
export interface NumberOptions {
  format?: string
  precision?: number
  currency?: string
}

/**
 * A total in the format of its field. A sum or an average has more digits than
 * the values it is made of: a small amount keeps three that count, so that it
 * is not written as 0. A number that a person wrote is shown as it is (asGiven).
 */
export function formatAmount(
  locale: string,
  value: Exact,
  options: NumberOptions | undefined,
  unit?: string,
  asGiven = false,
): string {
  const { format = 'integer', currency } = options ?? {}
  const digits = format === 'integer' ? 0 : (options?.precision ?? 2)
  const size = Math.abs(approximate(value))
  const needed = size > 0 ? 2 - Math.floor(Math.log10(size)) : 0
  const money = format === 'currency' && currency
  // Cents are cents, unless less than one is left.
  const extra = money && size >= 0.5 * 10 ** -digits ? digits : needed
  const fraction = asGiven
    ? { minimumFractionDigits: 0, maximumFractionDigits: 10 }
    : {
        minimumFractionDigits: digits,
        maximumFractionDigits: Math.min(10, Math.max(digits, extra)),
      }
  // Intl formats a decimal text with all its digits; a float would round them.
  const exact = (typeof value === 'string' ? numberToText(value) : value) as number
  let text: string
  if (money) text = formatNumber(locale, exact, { ...fraction, style: 'currency', currency })
  else if (format === 'percent') text = `${formatNumber(locale, exact, fraction)}%`
  else text = formatNumber(locale, exact, fraction)
  return unit ? `${text}\u00a0${unit}` : text
}
