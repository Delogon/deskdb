// How a metric block writes its number.

export interface MetricFormat {
  style: 'number' | 'currency' | 'percent' | 'duration'
  currency?: string
  precision?: number
}

/** From this size on a number is abbreviated. */
const ABBREVIATE = 10_000

/** A number of seconds as the two largest parts, such as "2 d 3 h". */
function duration(seconds: number, locale: string): string {
  let rest = Math.round(Math.abs(seconds))
  const parts: string[] = []
  for (const [unit, length] of [
    ['day', 86_400],
    ['hour', 3600],
    ['minute', 60],
    ['second', 1],
  ] as const) {
    const count = Math.floor(rest / length)
    rest -= count * length
    if (count > 0 || (unit === 'second' && parts.length === 0)) {
      const format = new Intl.NumberFormat(locale, {
        style: 'unit',
        unit,
        unitDisplay: 'short',
      })
      parts.push(format.format(count))
    }
    if (parts.length === 2) break
  }
  return `${seconds < 0 && Math.round(seconds) !== 0 ? '-' : ''}${parts.join(' ')}`
}

/** The number as it is shown, abbreviated when it is large, and in full. */
export function writeNumber(
  value: number,
  format: MetricFormat,
  locale: string,
): { short: string; full: string } {
  if (format.style === 'duration') {
    const text = duration(value, locale)
    return { short: text, full: text }
  }
  const digits = format.precision ?? 2
  const options: Intl.NumberFormatOptions =
    format.style === 'currency' && format.currency
      ? {
          style: 'currency',
          currency: format.currency,
          minimumFractionDigits: Math.min(2, digits),
          maximumFractionDigits: digits,
        }
      : { style: format.style === 'percent' ? 'percent' : 'decimal', maximumFractionDigits: digits }
  // A percent field holds 12 for 12 %.
  const scaled = format.style === 'percent' ? value / 100 : value
  const full = new Intl.NumberFormat(locale, options).format(scaled)
  if (Math.abs(value) < ABBREVIATE) return { short: full, full }
  const short = new Intl.NumberFormat(locale, {
    ...options,
    notation: 'compact',
    minimumFractionDigits: 0,
    maximumFractionDigits: 1,
  }).format(scaled)
  return { short, full }
}
