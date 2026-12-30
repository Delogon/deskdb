import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { Filter } from '../lib/api/generated'
import { aggregateOptions } from '../lib/api/viewData'
import {
  type AxisField,
  autoBucket,
  type Bucket,
  buildChart,
  type ChartRange,
  type ChartSettings,
  chartTable,
  type Formatting,
  isDateField,
  isDayField,
  isNumberField,
  isXField,
  metricLabel,
  PRESETS,
  rangeWindow,
  toCsv,
  withRange,
} from '../lib/chart'
import { saveText } from '../lib/download'
import { fill, useI18n } from '../lib/i18n'
import { ChartFigure } from './chart/ChartFigure'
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
  const numbers = metrics.map((m, i) => metricLabel(m, metricFields[i])).join(', ')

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
        <ChartFigure
          data={data}
          type={config.type}
          typeLabel={typeLabel}
          numbers={numbers}
          name={name}
          xName={x.name}
          asTable={asTable}
        />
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
