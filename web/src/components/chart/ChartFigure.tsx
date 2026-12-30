// The drawing of a chart with what reads it without seeing it: a summary, the
// keyboard, the legend and the table. The chart view and the chart block of a
// page both show this.
import { useEffect, useId, useMemo, useState } from 'react'
import {
  AUTO_POINTS,
  type ChartData,
  chartTable,
  extremes,
  type FigureType,
  MAX_SERIES,
} from '../../lib/chart'
import { fill, plural, useI18n } from '../../lib/i18n'
import { type Focus, Legend, Patterns, Plot } from './ChartPlot'
import { PieLegend, PiePlot, pieSlices } from './PiePlot'

/**
 * The size of the box a chart is drawn in, so that its text is not scaled away
 * and what stands below it, the legend, is not pushed out of the block.
 */
function useFittedSize(fit: boolean) {
  // Held as state: the box goes and comes back with the table.
  const [element, box] = useState<HTMLDivElement | null>(null)
  const [measured, setSize] = useState<{ width: number; height: number }>()
  useEffect(() => {
    if (!fit || !element || typeof ResizeObserver !== 'function') return
    const observer = new ResizeObserver(() => {
      const { clientWidth, clientHeight } = element
      if (clientWidth > 0 && clientHeight > 0) {
        setSize({ width: Math.max(clientWidth, 240), height: clientHeight })
      }
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [fit, element])
  return { box, size: fit ? measured : undefined }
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
  /**
   * Fill a box of a given height: the drawing takes what the rest leaves.
   * The parts are then children of a flex column.
   */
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
        <div
          {...(fit
            ? // It scrolls inside the block, so the keyboard reaches it.
              { role: 'region', 'aria-label': name, tabIndex: 0 }
            : {})}
          className={
            fit
              ? 'min-h-32 flex-1 basis-0 overflow-auto focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
              : 'max-h-[28rem] overflow-auto'
          }
        >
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
            // In a box, the drawing is laid over it, so that its own size
            // never decides the size of the box.
            className={`rounded-md focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
              fit
                ? 'relative min-h-28 flex-1 basis-0 [&>svg]:absolute [&>svg]:inset-0 [&>svg]:h-full'
                : ''
            }`}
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
            className={`text-sm font-medium ${fit ? 'empty:sr-only' : 'min-h-5'}`}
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
