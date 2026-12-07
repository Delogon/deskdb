import { useQuery } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { describe as describeError, unwrap } from '../lib/api/errors'
import { type AggregateAnswer, aggregateRecords, type Filter } from '../lib/api/generated'
import {
  AUTO_POINTS,
  type AxisField,
  autoBucket,
  BUCKETS,
  type Bucket,
  buildChart,
  CHART_TYPES,
  type ChartData,
  type ChartMetric,
  type ChartRange,
  type ChartSeries,
  type ChartSettings,
  type ChartType,
  chartTable,
  extremes,
  type Formatting,
  isDateField,
  isDayField,
  isNumberField,
  isSplitField,
  isXField,
  MAX_SERIES,
  metricLabel,
  niceScale,
  OPERATORS,
  type Operator,
  PRESETS,
  type RangePreset,
  rangeWindow,
  toCsv,
  withRange,
} from '../lib/chart'
import { fill, plural, useI18n } from '../lib/i18n'
import { SELECT_COLORS } from '../lib/selectColors'
import type { M7ViewProps } from './m7ViewProps'

export type { ChartSettings } from '../lib/chart'

const control =
  'inline-flex min-h-8 items-center justify-center gap-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

/** What BasePage hands the chart besides the shared props: the view's own filter and search. */
export interface ChartViewProps extends M7ViewProps<ChartSettings> {
  filter?: Filter
  search?: string
  /** The workspace's time zone: the zone of a chart saved before charts stored theirs. */
  workspaceTimeZone?: string
}

const WIDTH = 800
const HEIGHT = 320
const MARGIN = { left: 60, right: 16, top: 12, bottom: 44 }

function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** The shape of each series' markers and dashes: colour alone never tells series apart. */
const MARKERS = ['circle', 'square', 'triangle', 'diamond', 'cross', 'plus'] as const
const DASHES = ['', '6 3', '2 3', '8 3 2 3', '', '6 3']
const PATTERNS = ['solid', 'stripes', 'dots', 'lines', 'cross', 'bars'] as const

function seriesColor(i: number): string {
  return SELECT_COLORS[i % SELECT_COLORS.length]?.hex ?? '#3b6ded'
}

function Marker({ shape, x, y, color }: { shape: string; x: number; y: number; color: string }) {
  const r = 3.5
  switch (shape) {
    case 'square':
      return <rect x={x - r} y={y - r} width={2 * r} height={2 * r} fill={color} />
    case 'triangle':
      return (
        <polygon
          points={`${x},${y - r - 1} ${x + r + 1},${y + r} ${x - r - 1},${y + r}`}
          fill={color}
        />
      )
    case 'diamond':
      return (
        <polygon
          points={`${x},${y - r - 1} ${x + r + 1},${y} ${x},${y + r + 1} ${x - r - 1},${y}`}
          fill={color}
        />
      )
    case 'cross':
      return (
        <path
          d={`M${x - r},${y - r}L${x + r},${y + r}M${x + r},${y - r}L${x - r},${y + r}`}
          stroke={color}
          strokeWidth={2}
          fill="none"
        />
      )
    case 'plus':
      return (
        <path
          d={`M${x - r - 1},${y}L${x + r + 1},${y}M${x},${y - r - 1}L${x},${y + r + 1}`}
          stroke={color}
          strokeWidth={2}
          fill="none"
        />
      )
    default:
      return <circle cx={x} cy={y} r={r} fill={color} />
  }
}

function Patterns({ id, series }: { id: string; series: ChartSeries[] }) {
  const defs = []
  for (const [i, s] of series.entries()) {
    const color = seriesColor(i)
    const kind = PATTERNS[i % PATTERNS.length]
    const common = {
      id: `${id}-p${i}`,
      width: 8,
      height: 8,
      patternUnits: 'userSpaceOnUse' as const,
    }
    defs.push(
      <pattern key={s.key} {...common}>
        <rect width="8" height="8" fill={color} fillOpacity={kind === 'solid' ? 1 : 0.35} />
        {kind === 'stripes' ? (
          <path d="M-2,2L2,-2M0,8L8,0M6,10L10,6" stroke={color} strokeWidth="2" />
        ) : null}
        {kind === 'dots' ? <circle cx="4" cy="4" r="1.8" fill={color} /> : null}
        {kind === 'lines' ? <path d="M0,2H8M0,6H8" stroke={color} strokeWidth="1.5" /> : null}
        {kind === 'cross' ? <path d="M0,0L8,8M8,0L0,8" stroke={color} strokeWidth="1.5" /> : null}
        {kind === 'bars' ? <path d="M2,0V8M6,0V8" stroke={color} strokeWidth="1.5" /> : null}
      </pattern>,
    )
  }
  return <defs>{defs}</defs>
}

interface Focus {
  series: number
  point: number
}

function Plot({
  data,
  type,
  id,
  focus,
  onFocus,
  numberFormat,
}: {
  data: ChartData
  type: ChartType
  id: string
  focus: Focus | undefined
  onFocus: (focus: Focus | undefined) => void
  numberFormat: Intl.NumberFormat
}) {
  const stacked = type === 'stackedBar'
  const bars = type === 'bar' || stacked
  const n = data.points.length
  const inner = { w: WIDTH - MARGIN.left - MARGIN.right, h: HEIGHT - MARGIN.top - MARGIN.bottom }

  // Stacked bars add the series up, positives and negatives apart.
  const stacks = useMemo(
    () =>
      data.points.map((_, i) => {
        let pos = 0
        let neg = 0
        return data.series.map((s) => {
          const v = s.values[i] ?? 0
          if (v >= 0) {
            const base = pos
            pos += v
            return { from: base, to: pos }
          }
          const base = neg
          neg += v
          return { from: base, to: neg }
        })
      }),
    [data],
  )
  const scale = useMemo(() => {
    let lo = 0
    let hi = 0
    data.points.forEach((_, i) => {
      if (stacked) {
        for (const s of stacks[i] ?? []) {
          lo = Math.min(lo, s.from, s.to)
          hi = Math.max(hi, s.from, s.to)
        }
      } else {
        for (const s of data.series) {
          const v = s.values[i]
          if (v !== null && v !== undefined) {
            lo = Math.min(lo, v)
            hi = Math.max(hi, v)
          }
        }
      }
    })
    return niceScale(lo, hi)
  }, [data, stacked, stacks])
  const y = (v: number) =>
    MARGIN.top + inner.h - ((v - scale.min) / (scale.max - scale.min || 1)) * inner.h
  const band = inner.w / Math.max(n, 1)
  const cx = (i: number) => MARGIN.left + band * (i + 0.5)
  const step = Math.max(1, Math.ceil(n / 8))
  const barWidth = stacked ? band * 0.7 : (band * 0.8) / Math.max(data.series.length, 1)

  return (
    <svg
      viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
      className="h-auto w-full"
      aria-hidden="true"
      focusable="false"
    >
      <Patterns id={id} series={data.series} />
      {scale.ticks.map((tick) => (
        <g key={tick}>
          <line
            x1={MARGIN.left}
            x2={WIDTH - MARGIN.right}
            y1={y(tick)}
            y2={y(tick)}
            stroke="var(--db-border)"
            strokeWidth={tick === 0 ? 1.5 : 0.5}
          />
          <text
            x={MARGIN.left - 6}
            y={y(tick) + 4}
            textAnchor="end"
            fontSize="11"
            fill="var(--db-text-muted)"
          >
            {numberFormat.format(tick)}
          </text>
        </g>
      ))}
      {data.points.map((p, i) =>
        i % step === 0 ? (
          <text
            key={p.key}
            x={cx(i)}
            y={HEIGHT - MARGIN.bottom + 16}
            textAnchor="middle"
            fontSize="11"
            fill="var(--db-text-muted)"
          >
            {p.label.length > 16 ? `${p.label.slice(0, 15)}…` : p.label}
          </text>
        ) : null,
      )}
      {focus ? (
        <rect
          x={MARGIN.left + band * focus.point}
          y={MARGIN.top}
          width={band}
          height={inner.h}
          fill="var(--db-accent)"
          fillOpacity={0.1}
        />
      ) : null}
      {data.series.map((s, si) => {
        const color = seriesColor(si)
        if (bars) {
          return (
            <g key={s.key}>
              {s.values.map((v, i) => {
                if (v === null) return null
                const seg = stacks[i]?.[si]
                const top = stacked && seg ? y(Math.max(seg.from, seg.to)) : y(Math.max(v, 0))
                const bottom = stacked && seg ? y(Math.min(seg.from, seg.to)) : y(Math.min(v, 0))
                const x = stacked
                  ? cx(i) - barWidth / 2
                  : MARGIN.left + band * i + band * 0.1 + barWidth * si
                return (
                  <rect
                    key={data.points[i]?.key ?? i}
                    x={x}
                    y={top}
                    width={Math.max(barWidth - 1, 1)}
                    height={Math.max(bottom - top, 1)}
                    fill={`url(#${id}-p${si})`}
                    stroke={color}
                    strokeWidth={1}
                  />
                )
              })}
            </g>
          )
        }
        const pts = s.values
          .map((v, i) => (v === null ? null : { x: cx(i), y: y(v), i }))
          .filter((p): p is { x: number; y: number; i: number } => p !== null)
        const line = pts.map((p, k) => `${k === 0 ? 'M' : 'L'}${p.x},${p.y}`).join('')
        return (
          <g key={s.key}>
            {type === 'area' && pts.length > 0 ? (
              <path
                d={`${line}L${pts[pts.length - 1]?.x},${y(0)}L${pts[0]?.x},${y(0)}Z`}
                fill={`url(#${id}-p${si})`}
                fillOpacity={0.6}
              />
            ) : null}
            <path
              d={line}
              fill="none"
              stroke={color}
              strokeWidth={2}
              strokeDasharray={DASHES[si % DASHES.length]}
            />
            {n <= 60
              ? pts.map((p) => (
                  <Marker
                    key={p.i}
                    shape={MARKERS[si % MARKERS.length] ?? 'circle'}
                    x={p.x}
                    y={p.y}
                    color={color}
                  />
                ))
              : null}
          </g>
        )
      })}
      {focus && data.series[focus.series]?.values[focus.point] != null ? (
        <circle
          cx={cx(focus.point)}
          cy={y(data.series[focus.series]?.values[focus.point] ?? 0)}
          r={7}
          fill="none"
          stroke="var(--db-text)"
          strokeWidth={2}
        />
      ) : null}
      {data.points.map((p, i) => (
        // biome-ignore lint/a11y/noStaticElementInteractions: hovering reads a point; the keyboard does the same through the chart's arrow keys
        <rect
          key={`hit-${p.key}`}
          x={MARGIN.left + band * i}
          y={MARGIN.top}
          width={band}
          height={inner.h}
          fill="transparent"
          onMouseMove={() => onFocus({ series: focus?.series ?? 0, point: i })}
          onMouseLeave={() => onFocus(undefined)}
        />
      ))}
    </svg>
  )
}

function Legend({ data, type }: { data: ChartData; type: ChartType }) {
  const bars = type === 'bar' || type === 'stackedBar'
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {data.series.map((s, i) => (
        <li key={s.key} className="inline-flex items-center gap-1.5">
          <svg width="22" height="12" aria-hidden="true" focusable="false">
            {bars ? (
              <rect width="22" height="12" fill={`url(#legend-p${i})`} stroke={seriesColor(i)} />
            ) : (
              <>
                <line
                  x1="0"
                  x2="22"
                  y1="6"
                  y2="6"
                  stroke={seriesColor(i)}
                  strokeWidth="2"
                  strokeDasharray={DASHES[i % DASHES.length]}
                />
                <Marker
                  shape={MARKERS[i % MARKERS.length] ?? 'circle'}
                  x={11}
                  y={6}
                  color={seriesColor(i)}
                />
              </>
            )}
          </svg>
          {s.name}
        </li>
      ))}
    </ul>
  )
}

function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/csv;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = name
  link.click()
  URL.revokeObjectURL(url)
}

export function ChartView({
  name,
  tableId,
  viewId,
  fields,
  config,
  locked,
  onConfigChange,
  filter,
  search,
  workspaceTimeZone,
}: ChartViewProps) {
  const { t, locale } = useI18n()
  const id = useId()
  const axis: AxisField[] = useMemo(
    () => fields.map((f) => ({ id: f.id, name: f.name, type: f.type, options: f.options })),
    [fields],
  )
  const [editing, setEditing] = useState(false)
  const [asTable, setAsTable] = useState(false)
  const [range, setRange] = useState<ChartRange | undefined>(config?.range)
  const [focus, setFocus] = useState<Focus | undefined>()
  const savedRange = useRef(config?.range)
  useEffect(() => {
    // A settings change saved by the editor replaces the viewer's range.
    if (JSON.stringify(savedRange.current) !== JSON.stringify(config?.range)) {
      savedRange.current = config?.range
      setRange(config?.range)
    }
  }, [config?.range])

  const x = axis.find((f) => f.id === config?.x?.fieldId)
  const dated = x ? isDateField(x) : false
  const split = axis.find((f) => f.id === config?.splitFieldId)
  const metrics = config?.y ?? []
  const metricFields = metrics.map((m) => axis.find((f) => f.id === m.fieldId))
  const visibleConfig =
    config !== undefined &&
    x !== undefined &&
    metrics.length > 0 &&
    metrics.every((m, i) => m.operator === 'count' || metricFields[i] !== undefined)
  const timeZone = config?.x?.timeZone || workspaceTimeZone || browserTimeZone()
  const fmt: Formatting = {
    locale,
    timeZone,
    empty: t.chartEmptyValue,
    other: t.chartOtherSeries,
    quarter: t.chartQuarterPrefix,
    weekOf: t.chartWeekOf,
  }

  // "All" and an automatic bucket need the extent of the dates first.
  const wantAuto = dated && (!config?.x?.bucket || config.x.bucket === 'auto')
  const [now, setNow] = useState(() => new Date())
  const window = dated ? rangeWindow(range, now) : undefined
  const extent = useQuery({
    queryKey: ['chart-extent', tableId, viewId, x?.id, filter, search],
    enabled: visibleConfig && wantAuto && window === undefined,
    queryFn: () =>
      unwrap(
        aggregateRecords({
          path: { tableId },
          body: {
            metrics: [
              { operator: 'min', fieldId: x?.id },
              { operator: 'max', fieldId: x?.id },
            ],
            filter,
            search,
          },
        }),
      ),
  })
  let bucket: Bucket | undefined
  if (dated && x) {
    if (!wantAuto) bucket = config?.x?.bucket as Bucket
    else {
      let span = window ? window.to.getTime() - window.from.getTime() : undefined
      const g = extent.data?.groups?.[0]?.metrics
      if (span === undefined && g) {
        const lo = new Date(String(g[0]))
        const hi = new Date(String(g[1]))
        span = hi.getTime() - lo.getTime()
      }
      bucket = span === undefined ? undefined : autoBucket(span)
    }
    if (bucket && isDayField(x) && (bucket === 'minute' || bucket === 'hour')) bucket = 'day'
  }
  const ready = visibleConfig && (!dated || bucket !== undefined || (wantAuto && extent.isError))
  const body = {
    groupBy: [
      { fieldId: x?.id ?? '', ...(dated && bucket ? { bucket, timeZone, fill: !split } : {}) },
      ...(split ? [{ fieldId: split.id }] : []),
    ],
    metrics: metrics.map((m) => ({
      operator: m.operator,
      ...(m.fieldId ? { fieldId: m.fieldId } : {}),
    })),
    filter: x ? withRange(filter, x.id, isDayField(x), window) : filter,
    search,
  }
  const answer = useQuery<AggregateAnswer>({
    queryKey: ['chart', tableId, viewId, body],
    enabled: Boolean(ready && x),
    queryFn: () => unwrap(aggregateRecords({ path: { tableId }, body })),
  })

  const data =
    answer.data && x && config
      ? buildChart(answer.data.groups ?? [], config, x, split, metricFields, bucket, fmt)
      : undefined
  const numberFormat = useMemo(
    () => new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }),
    [locale],
  )

  if (editing || (config === undefined && !locked)) {
    return (
      <section aria-label={name} className="p-4">
        <ChartSettingsForm
          axis={axis}
          initial={config}
          onCancel={config ? () => setEditing(false) : undefined}
          onSave={(next) => {
            onConfigChange(next)
            setEditing(false)
          }}
        />
      </section>
    )
  }
  if (config === undefined) {
    return <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.chartNotSetUp}</p>
  }
  if (!visibleConfig || !x) {
    return (
      <section aria-label={name} className="p-6 text-sm text-[var(--db-text-muted)]">
        <p role="status">{t.chartHiddenField}</p>
      </section>
    )
  }

  const typeLabel = typeName(t, config.type)
  const table = data ? chartTable(data, x.name) : undefined
  const ex = data ? extremes(data) : undefined
  const numbers = metrics.map((m, i) => metricLabel(m, metricFields[i])).join(', ')
  const summary =
    data && data.points.length > 0
      ? [
          fill(t.chartSummary, {
            type: typeLabel,
            numbers,
            axis: x.name,
            count: data.points.length,
            first: data.points[0]?.label ?? '',
            last: data.points[data.points.length - 1]?.label ?? '',
          }),
          ex?.highest
            ? fill(t.chartSummaryHighest, {
                value: numberFormat.format(ex.highest.value),
                series: ex.highest.series,
                point: ex.highest.point,
              })
            : '',
          ex?.lowest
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
      : ''
  const active = focus && data ? data.series[focus.series] : undefined
  const readout =
    focus && data && active
      ? fill(t.chartPointReadout, {
          series: active.name,
          point: data.points[focus.point]?.label ?? '',
          value: numberFormat.format(active.values[focus.point] ?? 0),
        })
      : ''

  const onKey = (event: React.KeyboardEvent) => {
    if (!data || data.points.length === 0) return
    const cur = focus ?? { series: 0, point: 0 }
    const last = data.points.length - 1
    let next: Focus | undefined
    switch (event.key) {
      case 'ArrowRight':
        next = { ...cur, point: Math.min(last, focus ? cur.point + 1 : 0) }
        break
      case 'ArrowLeft':
        next = { ...cur, point: Math.max(0, focus ? cur.point - 1 : 0) }
        break
      case 'ArrowDown':
        next = { ...cur, series: Math.min(data.series.length - 1, focus ? cur.series + 1 : 0) }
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
    <section aria-label={name} className="flex flex-col gap-3 p-4">
      <div className="flex flex-wrap items-center gap-2">
        {dated ? (
          <fieldset className="flex flex-wrap items-center gap-1">
            <legend className="sr-only">{t.chartRangeLabel}</legend>
            {PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                className={`${control} ${(range?.preset ?? 'all') === preset ? 'border-[var(--db-accent)] font-semibold' : ''}`}
                aria-pressed={(range?.preset ?? 'all') === preset}
                onClick={() => {
                  setNow(new Date())
                  setRange({ ...range, preset })
                }}
              >
                {presetName(t, preset)}
              </button>
            ))}
            {(range?.preset ?? 'all') === 'custom' ? (
              <>
                <label className="text-xs">
                  {t.chartFrom}{' '}
                  <input
                    type="date"
                    className={control}
                    value={range?.from?.slice(0, 10) ?? ''}
                    onChange={(e) => setRange({ preset: 'custom', ...range, from: e.target.value })}
                  />
                </label>
                <label className="text-xs">
                  {t.chartTo}{' '}
                  <input
                    type="date"
                    className={control}
                    value={range?.to?.slice(0, 10) ?? ''}
                    onChange={(e) => setRange({ preset: 'custom', ...range, to: e.target.value })}
                  />
                </label>
              </>
            ) : null}
          </fieldset>
        ) : null}
        <span className="grow" />
        {dated && bucket ? (
          <span className="text-xs text-[var(--db-text-muted)]">
            {fill(t.chartBucketUsed, { bucket: bucketName(t, bucket), zone: timeZone })}
          </span>
        ) : null}
        <button
          type="button"
          className={control}
          aria-pressed={asTable}
          onClick={() => setAsTable(!asTable)}
        >
          {asTable ? t.chartShowChart : t.chartShowTable}
        </button>
        <button
          type="button"
          className={control}
          disabled={!table || table.rows.length === 0}
          onClick={() => table && download(`${name}.csv`, toCsv(table))}
        >
          {t.chartDownloadCsv}
        </button>
        {!locked ? (
          <button type="button" className={control} onClick={() => setEditing(true)}>
            {t.chartSetup}
          </button>
        ) : null}
      </div>

      {answer.isError || extent.isError ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(answer.error ?? extent.error)}
        </p>
      ) : !data ? (
        <p role="status" className="text-sm">
          {t.loading}
        </p>
      ) : data.points.length === 0 ? (
        <p role="status" className="text-sm text-[var(--db-text-muted)]">
          {t.chartNoData}
        </p>
      ) : (
        <>
          <p data-testid="chart-summary" className="text-sm">
            {summary}
          </p>
          {asTable && table ? (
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
                <Patterns id="legend" series={data.series} />
              </svg>
              {/* The chart is one tab stop that the arrow keys move through; the table is the alternative. */}
              <div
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
                <Plot
                  data={data}
                  type={config.type}
                  id={id.replaceAll(':', '')}
                  focus={focus}
                  onFocus={setFocus}
                  numberFormat={numberFormat}
                />
              </div>
              <p id={`${id}-hint`} className="text-xs text-[var(--db-text-muted)]">
                {t.chartKeyboardHint}
              </p>
              <p role="status" aria-live="polite" className="min-h-5 text-sm font-medium">
                {readout}
              </p>
              <Legend data={data} type={config.type} />
              <p className="text-xs text-[var(--db-text-muted)]">
                {plural(locale, data.points.length, {
                  one: t.chartPointsOne,
                  other: fill(t.chartPointsMany, { count: data.points.length }),
                })}
                {data.points.length >= AUTO_POINTS ? ` ${t.chartManyPoints}` : ''}
              </p>
            </>
          )}
        </>
      )}
    </section>
  )
}

type Messages = ReturnType<typeof useI18n>['t']

function presetName(t: Messages, preset: RangePreset): string {
  return {
    day: t.chartRangeDay,
    week: t.chartRangeWeek,
    month: t.chartRangeMonth,
    year: t.chartRangeYear,
    all: t.chartRangeAll,
    custom: t.chartRangeCustom,
  }[preset]
}

function bucketName(t: Messages, bucket: Bucket | 'auto'): string {
  return {
    auto: t.chartBucketAuto,
    minute: t.chartBucketMinute,
    hour: t.chartBucketHour,
    day: t.chartBucketDay,
    week: t.chartBucketWeek,
    month: t.chartBucketMonth,
    quarter: t.chartBucketQuarter,
    year: t.chartBucketYear,
  }[bucket]
}

function operatorName(t: Messages, op: Operator): string {
  return {
    count: t.chartOperatorCount,
    sum: t.chartOperatorSum,
    average: t.chartOperatorAverage,
    min: t.chartOperatorMin,
    max: t.chartOperatorMax,
  }[op]
}

function typeName(t: Messages, type: ChartType): string {
  return {
    line: t.chartTypeLine,
    area: t.chartTypeArea,
    bar: t.chartTypeBar,
    stackedBar: t.chartTypeStackedBar,
  }[type]
}

function timeZones(): string[] {
  try {
    return (Intl as unknown as { supportedValuesOf(key: string): string[] }).supportedValuesOf(
      'timeZone',
    )
  } catch {
    return []
  }
}

/** The form that sets what the chart shows. */
function ChartSettingsForm({
  axis,
  initial,
  onSave,
  onCancel,
}: {
  axis: AxisField[]
  initial: ChartSettings | undefined
  onSave: (settings: ChartSettings) => void
  onCancel: (() => void) | undefined
}) {
  const { t } = useI18n()
  const xFields = axis.filter(isXField)
  const numberFields = axis.filter(isNumberField)
  const splitFields = axis.filter(isSplitField)
  const [type, setType] = useState<ChartType>(initial?.type ?? 'line')
  const [xId, setXId] = useState(initial?.x.fieldId ?? xFields[0]?.id ?? '')
  const [bucket, setBucket] = useState<Bucket | 'auto'>(initial?.x.bucket ?? 'auto')
  const [zone, setZone] = useState(initial?.x.timeZone ?? '')
  const [y, setY] = useState<ChartMetric[]>(
    initial?.y?.length ? initial.y : [{ operator: 'count' }],
  )
  const [splitId, setSplitId] = useState(initial?.splitFieldId ?? '')
  const [preset, setPreset] = useState<RangePreset>(initial?.range?.preset ?? 'all')
  const [from, setFrom] = useState(initial?.range?.from?.slice(0, 10) ?? '')
  const [to, setTo] = useState(initial?.range?.to?.slice(0, 10) ?? '')
  const x = axis.find((f) => f.id === xId)
  const dated = x ? isDateField(x) : false
  const valid =
    x !== undefined &&
    y.length > 0 &&
    y.every((m) => m.operator === 'count' || m.fieldId) &&
    (!dated || preset !== 'custom' || (from !== '' && to !== '' && from < to))
  const label = 'flex flex-col gap-1 text-xs font-medium'
  const zonesList = useMemo(timeZones, [])
  const listId = useId()

  const submit = (event: React.FormEvent) => {
    event.preventDefault()
    if (!valid || !x) return
    const next: ChartSettings = {
      type,
      x: dated ? { fieldId: x.id, bucket, ...(zone ? { timeZone: zone } : {}) } : { fieldId: x.id },
      y: y.map((m) => (m.operator === 'count' ? { operator: 'count' } : m)),
      ...(splitId && splitId !== x.id ? { splitFieldId: splitId } : {}),
      ...(dated ? { range: preset === 'custom' ? { preset, from, to } : { preset } } : {}),
    }
    onSave(next)
  }

  return (
    <form
      onSubmit={submit}
      className="grid max-w-3xl gap-3 sm:grid-cols-2"
      aria-label={t.chartSetup}
    >
      <label className={label}>
        {t.chartType}
        <select
          className={control}
          value={type}
          onChange={(e) => setType(e.target.value as ChartType)}
        >
          {CHART_TYPES.map((c) => (
            <option key={c} value={c}>
              {typeName(t, c)}
            </option>
          ))}
        </select>
      </label>
      <label className={label}>
        {t.chartXAxis}
        <select className={control} value={xId} onChange={(e) => setXId(e.target.value)}>
          {xFields.map((f) => (
            <option key={f.id} value={f.id}>
              {f.name}
            </option>
          ))}
        </select>
      </label>
      {dated ? (
        <>
          <label className={label}>
            {t.chartBucket}
            <select
              className={control}
              value={bucket}
              onChange={(e) => setBucket(e.target.value as Bucket | 'auto')}
            >
              {(['auto', ...BUCKETS] as const).map((b) => (
                <option key={b} value={b}>
                  {bucketName(t, b)}
                </option>
              ))}
            </select>
          </label>
          <label className={label}>
            {t.chartTimeZone}
            <input
              className={control}
              list={listId}
              value={zone}
              placeholder={t.chartTimeZoneHint}
              onChange={(e) => setZone(e.target.value)}
            />
            <datalist id={listId}>
              {zonesList.map((z) => (
                <option key={z} value={z} />
              ))}
            </datalist>
          </label>
        </>
      ) : null}
      <fieldset className="flex flex-col gap-2 sm:col-span-2">
        <legend className="text-xs font-medium">{t.chartYAxis}</legend>
        {y.map((m, i) => (
          // The list has no ids: a row is its position.
          // biome-ignore lint/suspicious/noArrayIndexKey: rows are edited in place
          <div key={i} className="flex flex-wrap items-center gap-2">
            <select
              aria-label={t.chartOperator}
              className={control}
              value={m.operator}
              onChange={(e) => {
                const operator = e.target.value as Operator
                setY(
                  y.map((r, k) =>
                    k === i
                      ? { operator, fieldId: operator === 'count' ? undefined : r.fieldId }
                      : r,
                  ),
                )
              }}
            >
              {OPERATORS.map((o) => (
                <option key={o} value={o}>
                  {operatorName(t, o)}
                </option>
              ))}
            </select>
            {m.operator !== 'count' ? (
              <select
                aria-label={t.chartField}
                className={control}
                value={m.fieldId ?? ''}
                onChange={(e) =>
                  setY(y.map((r, k) => (k === i ? { ...r, fieldId: e.target.value } : r)))
                }
              >
                <option value="">{t.chartChooseField}</option>
                {numberFields.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.name}
                  </option>
                ))}
              </select>
            ) : null}
            {y.length > 1 ? (
              <button
                type="button"
                className={control}
                onClick={() => setY(y.filter((_, k) => k !== i))}
              >
                {t.chartRemoveNumber}
              </button>
            ) : null}
          </div>
        ))}
        {y.length < 3 ? (
          <button
            type="button"
            className={`${control} self-start`}
            onClick={() => setY([...y, { operator: 'count' }])}
          >
            {t.chartAddNumber}
          </button>
        ) : null}
      </fieldset>
      <label className={label}>
        {t.chartSplit}
        <select className={control} value={splitId} onChange={(e) => setSplitId(e.target.value)}>
          <option value="">{t.chartNoSplit}</option>
          {splitFields
            .filter((f) => f.id !== xId)
            .map((f) => (
              <option key={f.id} value={f.id}>
                {f.name}
              </option>
            ))}
        </select>
      </label>
      {dated ? (
        <>
          <label className={label}>
            {t.chartDefaultRange}
            <select
              className={control}
              value={preset}
              onChange={(e) => setPreset(e.target.value as RangePreset)}
            >
              {PRESETS.map((p) => (
                <option key={p} value={p}>
                  {presetName(t, p)}
                </option>
              ))}
            </select>
          </label>
          {preset === 'custom' ? (
            <div className="flex gap-2">
              <label className={label}>
                {t.chartFrom}
                <input
                  type="date"
                  className={control}
                  value={from}
                  onChange={(e) => setFrom(e.target.value)}
                />
              </label>
              <label className={label}>
                {t.chartTo}
                <input
                  type="date"
                  className={control}
                  value={to}
                  onChange={(e) => setTo(e.target.value)}
                />
              </label>
            </div>
          ) : null}
        </>
      ) : null}
      <div className="flex gap-2 sm:col-span-2">
        <button type="submit" className={control} disabled={!valid}>
          {t.chartApply}
        </button>
        {onCancel ? (
          <button type="button" className={control} onClick={onCancel}>
            {t.cancel}
          </button>
        ) : null}
      </div>
    </form>
  )
}

export default ChartView
