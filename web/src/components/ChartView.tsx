import { useQuery } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { Filter } from '../lib/api/generated'
import { aggregateOptions } from '../lib/api/viewData'
import {
  AUTO_POINTS,
  type AxisField,
  autoBucket,
  type Bucket,
  buildChart,
  type ChartRange,
  type ChartSettings,
  chartTable,
  extremes,
  type Formatting,
  isDateField,
  isDayField,
  isNumberField,
  isXField,
  MAX_SERIES,
  metricLabel,
  PRESETS,
  rangeWindow,
  toCsv,
  withRange,
} from '../lib/chart'
import { saveText } from '../lib/download'
import { fill, plural, useI18n } from '../lib/i18n'
import { type Focus, Legend, Patterns, Plot } from './chart/ChartPlot'
import { bucketName, ChartSettingsForm, presetName, typeName } from './chart/ChartSettingsForm'
import { browserTimeZone, control } from './chart/shared'
import type { ViewKindProps } from './viewKindProps'

export type { ChartSettings } from '../lib/chart'

/** What BasePage hands the chart besides the shared props: the view's own filter and search. */
export interface ChartViewProps extends ViewKindProps<ChartSettings> {
  filter?: Filter
  search?: string
  /** The workspace's time zone: the zone of a chart saved before charts stored theirs. */
  workspaceTimeZone?: string
}

function download(name: string, text: string) {
  saveText(text, name, 'text/csv;charset=utf-8')
}

export function ChartView({
  name,
  tableId,
  viewId,
  fields,
  config: savedConfig,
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
  // The settings being edited, while they are valid: the chart follows them
  // before they are saved.
  const [draft, setDraft] = useState<ChartSettings | undefined>()
  const settingUp = editing || (savedConfig === undefined && !locked)
  const previewing = settingUp && draft !== undefined
  const config = previewing ? draft : savedConfig
  const [asTable, setAsTable] = useState(false)
  const [range, setRange] = useState<ChartRange | undefined>(savedConfig?.range)
  const [focus, setFocus] = useState<Focus | undefined>()
  const savedRange = useRef(savedConfig?.range)
  useEffect(() => {
    // A settings change saved by the editor replaces the viewer's range.
    if (JSON.stringify(savedRange.current) !== JSON.stringify(savedConfig?.range)) {
      savedRange.current = savedConfig?.range
      setRange(savedConfig?.range)
    }
  }, [savedConfig?.range])

  const x = axis.find((f) => f.id === config?.x?.fieldId)
  const dated = x ? isDateField(x) : false
  const split = axis.find((f) => f.id === config?.splitFieldId)
  const metrics = config?.y ?? []
  const metricFields = metrics.map((m) => axis.find((f) => f.id === m.fieldId))
  const visibleConfig =
    config !== undefined &&
    x !== undefined &&
    isXField(x) &&
    metrics.length > 0 &&
    metrics.every((m, i) => {
      const field = metricFields[i]
      return m.operator === 'count' || (field !== undefined && isNumberField(field))
    })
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
  const shownRange = previewing ? draft.range : range
  const window = dated ? rangeWindow(shownRange, now) : undefined
  const extent = useQuery({
    ...aggregateOptions(tableId, {
      metrics: [
        { operator: 'min', fieldId: x?.id },
        { operator: 'max', fieldId: x?.id },
      ],
      filter,
      search,
    }),
    enabled: visibleConfig && wantAuto && window === undefined,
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
  const answer = useQuery({ ...aggregateOptions(tableId, body), enabled: Boolean(ready && x) })

  const data =
    answer.data && x && config
      ? buildChart(answer.data.groups ?? [], config, x, split, metricFields, bucket, fmt)
      : undefined
  const numberFormat = useMemo(
    () => new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }),
    [locale],
  )

  const form = settingUp ? (
    <section aria-label={name} className="p-4 pb-0">
      <ChartSettingsForm
        axis={axis}
        initial={savedConfig}
        onChange={setDraft}
        onCancel={
          savedConfig
            ? () => {
                setEditing(false)
                setDraft(undefined)
              }
            : undefined
        }
        onSave={(next) => {
          onConfigChange(next)
          setEditing(false)
          setDraft(undefined)
        }}
      />
    </section>
  ) : null
  if (!settingUp && config === undefined) {
    return <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.chartNotSetUp}</p>
  }
  if (config === undefined || !visibleConfig || !x) {
    // While setting up, an incomplete form shows the form alone.
    if (settingUp) return form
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

  const chart = (
    <section aria-label={settingUp ? t.chartPreview : name} className="flex flex-col gap-3 p-4">
      <div className={`flex flex-wrap items-center gap-2 ${settingUp ? 'hidden' : ''}`}>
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
  return settingUp ? (
    <>
      {form}
      {chart}
    </>
  ) : (
    chart
  )
}

export default ChartView
