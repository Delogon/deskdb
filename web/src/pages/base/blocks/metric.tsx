import { ArrowDown, ArrowUp, Minus } from 'lucide-react'
import { numberToText } from '../../../lib/api/exact'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { type MetricFormat, writeNumber } from './metricFormat'
import type { BlockComponentProps } from './types'

export const hasData = true

interface MetricNumber {
  /** A number with more digits than a float holds arrives as marked text. */
  value?: number | string | null
  countKind?: 'capped' | 'estimate'
  hidden?: boolean
}

interface MetricResult extends MetricNumber {
  format: MetricFormat
  previous?: MetricNumber
  period?: 'day' | 'week' | 'month' | 'quarter' | 'year'
}

export default function MetricBlock({ props, result }: BlockComponentProps<'metric'>) {
  const { locale } = useI18n()
  const text = usePageText()
  const answer = result as unknown as MetricResult
  const { format, previous } = answer

  // A sum over nothing is nothing to add, so 0; an average of nothing is none.
  const read = (n: MetricNumber): number | null => {
    const value = n.value ?? (props.aggregate?.fn === 'sum' ? 0 : null)
    return value === null ? null : Number(numberToText(value))
  }
  const write = (n: MetricNumber) => {
    if (n.hidden) return { short: text.pageMetricHidden, full: text.pageMetricHidden }
    const value = read(n)
    if (value === null) return { short: '–', full: text.pageMetricNoValue }
    const { short, full } = writeNumber(value, format, locale)
    const bound =
      n.countKind === 'capped'
        ? text.pageMetricOver
        : n.countKind === 'estimate'
          ? text.pageMetricAbout
          : undefined
    return bound
      ? { short: fill(bound, { value: short }), full: fill(bound, { value: full }) }
      : { short, full }
  }
  const periods = {
    day: text.pageMetricPreviousDay,
    week: text.pageMetricPreviousWeek,
    month: text.pageMetricPreviousMonth,
    quarter: text.pageMetricPreviousQuarter,
    year: text.pageMetricPreviousYear,
  }
  const compared = answer.period
    ? periods[answer.period]
    : props.compare?.label || text.pageMetricComparison

  // A change is shown only between two exact numbers.
  let change: { up: number; text: string } | undefined
  const now = read(answer)
  const before = previous ? read(previous) : null
  if (previous && now !== null && before !== null && !answer.countKind && !previous.countKind) {
    if (!answer.hidden && !previous.hidden) {
      const difference = now - before
      const sign = difference > 0 ? '+' : ''
      let shown = sign + writeNumber(difference, format, locale).short
      if (before !== 0 && format.style !== 'percent') {
        const share = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 })
        shown += ` (${sign}${share.format(difference / Math.abs(before))})`
      }
      change = { up: Math.sign(difference), text: shown }
    }
  }
  const Arrow = change?.up === 1 ? ArrowUp : change?.up === -1 ? ArrowDown : Minus

  const value = write(answer)
  const other = previous ? write(previous) : undefined
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <p className="break-words text-sm text-[var(--db-text-muted)]">{props.label}</p>
      <p
        title={value.full}
        className={`break-words font-semibold tabular-nums ${answer.hidden ? 'text-sm' : 'text-2xl'}`}
      >
        <span aria-hidden={value.full !== value.short || undefined}>{value.short}</span>
        {value.full !== value.short ? <span className="sr-only">{value.full}</span> : null}
      </p>
      {other ? (
        <p className="flex flex-wrap items-center gap-x-2 text-xs text-[var(--db-text-muted)]">
          {change ? (
            <span className="inline-flex items-center gap-0.5 font-medium text-[var(--db-text)]">
              <Arrow aria-hidden="true" className="h-3.5 w-3.5" />
              {change.text}
            </span>
          ) : null}
          <span title={other.full}>
            {compared}: {other.short}
          </span>
        </p>
      ) : null}
    </div>
  )
}
