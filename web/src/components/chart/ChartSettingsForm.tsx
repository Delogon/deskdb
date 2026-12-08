import { useEffect, useId, useMemo, useState } from 'react'
import {
  type AxisField,
  BUCKETS,
  type Bucket,
  CHART_TYPES,
  type ChartMetric,
  type ChartSettings,
  type ChartType,
  isDateField,
  isNumberField,
  isSplitField,
  isXField,
  OPERATORS,
  type Operator,
  PRESETS,
  type RangePreset,
} from '../../lib/chart'
import { type Messages, useI18n } from '../../lib/i18n'
import { control } from './shared'

export function presetName(t: Messages, preset: RangePreset): string {
  return {
    day: t.chartRangeDay,
    week: t.chartRangeWeek,
    month: t.chartRangeMonth,
    year: t.chartRangeYear,
    all: t.chartRangeAll,
    custom: t.chartRangeCustom,
  }[preset]
}

export function bucketName(t: Messages, bucket: Bucket | 'auto'): string {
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

export function operatorName(t: Messages, op: Operator): string {
  return {
    count: t.chartOperatorCount,
    sum: t.chartOperatorSum,
    average: t.chartOperatorAverage,
    min: t.chartOperatorMin,
    max: t.chartOperatorMax,
  }[op]
}

export function typeName(t: Messages, type: ChartType): string {
  return {
    line: t.chartTypeLine,
    area: t.chartTypeArea,
    bar: t.chartTypeBar,
    stackedBar: t.chartTypeStackedBar,
  }[type]
}

export function timeZones(): string[] {
  try {
    return (Intl as unknown as { supportedValuesOf(key: string): string[] }).supportedValuesOf(
      'timeZone',
    )
  } catch {
    return []
  }
}

/** Bars for a category on the x axis, a line for dates: what reads best by default. */
export function defaultChartType(x: AxisField | undefined): ChartType {
  return x && !isDateField(x) ? 'bar' : 'line'
}

/** The form that sets what the chart shows. */
export function ChartSettingsForm({
  axis,
  initial,
  onSave,
  onChange,
  onCancel,
}: {
  axis: AxisField[]
  initial: ChartSettings | undefined
  onSave: (settings: ChartSettings) => void
  /** Called with the current settings whenever they are valid, undefined when they are not. */
  onChange?: (settings: ChartSettings | undefined) => void
  onCancel: (() => void) | undefined
}) {
  const { t } = useI18n()
  const xFields = axis.filter(isXField)
  const numberFields = axis.filter(isNumberField)
  const splitFields = axis.filter(isSplitField)
  const [xId, setXId] = useState(initial?.x.fieldId ?? xFields[0]?.id ?? '')
  // Until a type is chosen, a new chart takes the type that suits its x axis.
  const [chosenType, setChosenType] = useState<ChartType | undefined>(initial?.type)
  const type = chosenType ?? defaultChartType(axis.find((f) => f.id === xId))
  const setType = setChosenType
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

  const current: ChartSettings | undefined =
    valid && x
      ? {
          type,
          x: dated
            ? { fieldId: x.id, bucket, ...(zone ? { timeZone: zone } : {}) }
            : { fieldId: x.id },
          y: y.map((m) => (m.operator === 'count' ? { operator: 'count' } : m)),
          ...(splitId && splitId !== x.id ? { splitFieldId: splitId } : {}),
          ...(dated ? { range: preset === 'custom' ? { preset, from, to } : { preset } } : {}),
        }
      : undefined
  const currentKey = JSON.stringify(current)
  // biome-ignore lint/correctness/useExhaustiveDependencies: the key stands for the settings
  useEffect(() => onChange?.(current), [currentKey, onChange])

  const submit = (event: React.FormEvent) => {
    event.preventDefault()
    if (current) onSave(current)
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
