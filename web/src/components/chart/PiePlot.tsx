// The pie of a page's chart block: one series, one slice per point.
import { type ChartData, MAX_SERIES } from '../../lib/chart'
import { useI18n } from '../../lib/i18n'
import { type Focus, Patterns, seriesColor } from './ChartPlot'

export interface Slice {
  key: string
  label: string
  value: number
  /** Its part of the whole, 0 to 1. */
  share: number
}

/**
 * The slices of the first series, the largest first, those beyond twelve summed
 * as "other". Undefined when the numbers have no parts of a whole: a negative
 * one, or nothing but zeros.
 */
export function pieSlices(data: ChartData, other: string): Slice[] | undefined {
  const values = data.points.map((p, i) => ({ ...p, value: data.series[0]?.values[i] ?? 0 }))
  if (values.some((v) => v.value < 0)) return undefined
  const sorted = values.filter((v) => v.value > 0).sort((a, b) => b.value - a.value)
  const total = sorted.reduce((sum, v) => sum + v.value, 0)
  if (total <= 0) return undefined
  const rest = sorted.slice(MAX_SERIES)
  const kept = sorted.slice(0, MAX_SERIES)
  if (rest.length > 0) {
    const value = rest.reduce((sum, v) => sum + v.value, 0)
    kept.push({ key: '\u0000other', label: other, value })
  }
  return kept.map((v) => ({ ...v, share: v.value / total }))
}

const SIZE = 220
const R = 104

export function PiePlot({
  slices,
  id,
  focus,
  onFocus,
}: {
  slices: Slice[]
  id: string
  focus: number | undefined
  onFocus: (focus: Focus | undefined) => void
}) {
  let turned = 0
  const at = (share: number) => {
    const angle = share * 2 * Math.PI - Math.PI / 2
    return `${SIZE / 2 + R * Math.cos(angle)},${SIZE / 2 + R * Math.sin(angle)}`
  }
  return (
    <svg
      viewBox={`0 0 ${SIZE} ${SIZE}`}
      className="mx-auto h-auto w-full max-w-[220px]"
      aria-hidden="true"
      focusable="false"
    >
      <Patterns
        id={id}
        series={slices.map((s) => ({ key: s.key, name: s.label, metric: 0, values: [] }))}
      />
      {slices.map((slice, i) => {
        const from = turned
        turned += slice.share
        const shape = {
          fill: `url(#${id}-p${i})`,
          stroke: focus === i ? 'var(--db-text)' : seriesColor(i),
          strokeWidth: focus === i ? 3 : 1,
          onMouseMove: () => onFocus({ series: 0, point: i }),
          onMouseLeave: () => onFocus(undefined),
        }
        // An arc cannot go all the way round: one slice is a circle.
        return slices.length === 1 ? (
          <circle key={slice.key} cx={SIZE / 2} cy={SIZE / 2} r={R} {...shape} />
        ) : (
          <path
            key={slice.key}
            d={`M${SIZE / 2},${SIZE / 2}L${at(from)}A${R},${R} 0 ${slice.share > 0.5 ? 1 : 0} 1 ${at(turned)}Z`}
            {...shape}
          />
        )
      })}
    </svg>
  )
}

export function PieLegend({
  slices,
  id,
  numberFormat,
}: {
  slices: Slice[]
  id: string
  numberFormat: Intl.NumberFormat
}) {
  const { locale } = useI18n()
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 })
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {slices.map((slice, i) => (
        <li key={slice.key} className="inline-flex items-center gap-1.5">
          <svg width="22" height="12" aria-hidden="true" focusable="false">
            <rect width="22" height="12" fill={`url(#${id}-p${i})`} stroke={seriesColor(i)} />
          </svg>
          {slice.label}: {numberFormat.format(slice.value)} ({percent.format(slice.share)})
        </li>
      ))}
    </ul>
  )
}
