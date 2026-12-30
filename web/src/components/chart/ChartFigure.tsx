// The drawing of a chart with what reads it without seeing it: a summary, the
// keyboard, the legend and the table. The chart view and the chart block of a
// page both show this.
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  AUTO_POINTS,
  type ChartData,
  chartTable,
  extremes,
  type FigureType,
  MAX_SERIES,
} from '../../lib/chart'
import { fill, plural, useI18n } from '../../lib/i18n'
import { type Focus, HEIGHT, Legend, Patterns, Plot, WIDTH } from './ChartPlot'
import { PieLegend, PiePlot, pieSlices } from './PiePlot'

/** The width of the box a chart is drawn in, so that its text is not scaled away. */
function useFittedSize(fit: boolean) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  useEffect(() => {
    const element = box.current
    if (!fit || !element || typeof ResizeObserver !== 'function') return
    const observer = new ResizeObserver(() => setWidth(Math.round(element.clientWidth)))
    observer.observe(element)
    return () => observer.disconnect()
  }, [fit])
  const size =
    fit && width > 0
      ? {
          width: Math.max(width, 240),
          height: Math.round(Math.min(HEIGHT, Math.max(200, width * (HEIGHT / WIDTH)))),
        }
      : undefined
  return { box, size }
}

export function ChartFigure({
  data,
  type,
  typeLabel,
  numbers,
  name,
  xName,
  asTable,
  fit = false,
}: {
  data: ChartData
  type: FigureType
  typeLabel: string
  /** The names of the numbers that are drawn. */
  numbers: string
  name: string
  xName: string
  asTable: boolean
  /** Draw at the width of the box instead of scaling to it. */
  fit?: boolean
}) {
  const { t, locale } = useI18n()
  const id = useId().replaceAll(':', '')
  const [focus, setFocus] = useState<Focus | undefined>()
  const { box, size } = useFittedSize(fit)
  const numberFormat = useMemo(
    () => new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }),
    [locale],
  )
  // A pie has no share to draw of a negative number: the table says it all.
  const pie = type === 'pie' ? pieSlices(data, t.chartOtherSeries) : undefined
  const noPie = type === 'pie' && !pie
  const table = chartTable(data, xName)
  const ex = extremes(data)
  const summary = [
    fill(t.chartSummary, {
      type: typeLabel,
      numbers,
      axis: xName,
      count: data.points.length,
      first: data.points[0]?.label ?? '',
      last: data.points[data.points.length - 1]?.label ?? '',
    }),
    ex.highest
      ? fill(t.chartSummaryHighest, {
          value: numberFormat.format(ex.highest.value),
          series: ex.highest.series,
          point: ex.highest.point,
        })
      : '',
    ex.lowest
      ? fill(t.chartSummaryLowest, {
          value: numberFormat.format(ex.lowest.value),
          series: ex.lowest.series,
          point: ex.lowest.point,
        })
      : '',
    data.folded ? fill(t.chartSummaryOther, { max: MAX_SERIES }) : '',
  ]
    .filter(Boolean)
    .join(' ')
  // The keyboard walks the slices of a pie and the points of any other chart.
  const labels = (pie ?? data.points).map((p) => p.label)
  const seriesCount = pie ? 1 : data.series.length
  const active = focus ? data.series[focus.series] : undefined
  const readout =
    focus && active
      ? fill(t.chartPointReadout, {
          series: active.name,
          point: labels[focus.point] ?? '',
          value: numberFormat.format(
            (pie ? pie[focus.point]?.value : active.values[focus.point]) ?? 0,
          ),
        })
      : ''

  const onKey = (event: React.KeyboardEvent) => {
    if (labels.length === 0) return
    const cur = focus ?? { series: 0, point: 0 }
    const last = labels.length - 1
    let next: Focus | undefined
    switch (event.key) {
      case 'ArrowRight':
        next = { ...cur, point: Math.min(last, focus ? cur.point + 1 : 0) }
        break
      case 'ArrowLeft':
        next = { ...cur, point: Math.max(0, focus ? cur.point - 1 : 0) }
        break
      case 'ArrowDown':
        next = { ...cur, series: Math.min(seriesCount - 1, focus ? cur.series + 1 : 0) }
        break
      case 'ArrowUp':
        next = { ...cur, series: Math.max(0, focus ? cur.series - 1 : 0) }
        break
      case 'Home':
        next = { ...cur, point: 0 }
        break
      case 'End':
        next = { ...cur, point: last }
        break
      case 'Escape':
        setFocus(undefined)
        return
      default:
        return
    }
    event.preventDefault()
    setFocus(next)
  }

  return (
    <>
      <p data-testid="chart-summary" className={fit ? 'sr-only' : 'text-sm'}>
        {summary}
      </p>
      {asTable || noPie ? (
        <div className="max-h-[28rem] overflow-auto">
          <table className="min-w-full border-collapse text-sm">
            <caption className="sr-only">{name}</caption>
            <thead>
              <tr>
                {table.headers.map((h) => (
                  <th
                    key={h.key}
                    scope="col"
                    className="border border-[var(--db-border)] bg-[var(--db-surface-muted)] px-2 py-1 text-left"
                  >
                    {h.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {table.rows.map((row) => (
                <tr key={row.key}>
                  {row.cells.map((cell) => (
                    <td
                      key={cell.key}
                      className="border border-[var(--db-border)] px-2 py-1 tabular-nums"
                    >
                      {cell.text}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          {/* The legend swatches use the same patterns as the plot. */}
          <svg width="0" height="0" aria-hidden="true" focusable="false" className="absolute">
            <Patterns
              id={`${id}-l`}
              series={
                pie ? pie.map((s) => ({ ...s, name: s.label, metric: 0, values: [] })) : data.series
              }
            />
          </svg>
          {/* The chart is one tab stop that the arrow keys move through; the table is the alternative. */}
          <div
            ref={box}
            role="application"
            // biome-ignore lint/a11y/noNoninteractiveTabindex: one tab stop for the whole chart
            tabIndex={0}
            aria-roledescription={t.chartRoleDescription}
            aria-label={summary || name}
            aria-describedby={`${id}-hint`}
            className="rounded-md focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            onKeyDown={onKey}
            onBlur={() => setFocus(undefined)}
          >
            {pie ? (
              <PiePlot slices={pie} id={id} focus={focus?.point} onFocus={setFocus} />
            ) : (
              <Plot
                data={data}
                type={type === 'pie' ? 'bar' : type}
                id={id}
                focus={focus}
                onFocus={setFocus}
                numberFormat={numberFormat}
                size={size}
              />
            )}
          </div>
          <p id={`${id}-hint`} className={fit ? 'sr-only' : 'text-xs text-[var(--db-text-muted)]'}>
            {t.chartKeyboardHint}
          </p>
          <p
            role="status"
            aria-live="polite"
            className={`text-sm font-medium ${fit ? '' : 'min-h-5'}`}
          >
            {readout}
          </p>
          {pie ? (
            <PieLegend slices={pie} id={`${id}-l`} numberFormat={numberFormat} />
          ) : (
            <Legend data={data} type={type === 'pie' ? 'bar' : type} id={`${id}-l`} />
          )}
          {fit ? null : (
            <p className="text-xs text-[var(--db-text-muted)]">
              {plural(locale, data.points.length, {
                one: t.chartPointsOne,
                other: fill(t.chartPointsMany, { count: data.points.length }),
              })}
              {data.points.length >= AUTO_POINTS ? ` ${t.chartManyPoints}` : ''}
            </p>
          )}
        </>
      )}
    </>
  )
}
