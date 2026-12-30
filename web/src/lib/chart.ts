import { numberToText } from './api/exact'
import type { AggregateGroupAnswer, Filter } from './api/generated'
import { canSplitBy, isDayOnly, isNumeric, isTemporal } from './fieldTypes'

// The model behind the chart view: turning the aggregate answer into
// points and series, the automatic bucket, the time range, the screen reader
// summary and the CSV. It has no React in it, so it is tested alone.

export type ChartType = 'line' | 'area' | 'bar' | 'stackedBar'
/** What can be drawn: the types of a chart view, and the pie of a page's chart block. */
export type FigureType = ChartType | 'pie'
export type Bucket = 'minute' | 'hour' | 'day' | 'week' | 'month' | 'quarter' | 'year'
export type Operator = 'count' | 'sum' | 'average' | 'min' | 'max'
export type RangePreset = 'day' | 'week' | 'month' | 'year' | 'all' | 'custom'

export interface ChartMetric {
  operator: Operator
  fieldId?: string
}

export interface ChartRange {
  preset: RangePreset
  from?: string
  to?: string
}

/** The settings of a chart view, as the server stores them. */
export interface ChartSettings {
  type: ChartType
  x: { fieldId: string; bucket?: Bucket | 'auto'; timeZone?: string }
  y: ChartMetric[]
  splitFieldId?: string
  range?: ChartRange
}

export const CHART_TYPES: readonly ChartType[] = ['line', 'area', 'bar', 'stackedBar']
export const BUCKETS: readonly Bucket[] = [
  'minute',
  'hour',
  'day',
  'week',
  'month',
  'quarter',
  'year',
]
export const OPERATORS: readonly Operator[] = ['count', 'sum', 'average', 'min', 'max']
export const PRESETS: readonly RangePreset[] = ['day', 'week', 'month', 'year', 'all', 'custom']

/** At most this many series are drawn; the rest is summed as "other". */
export const MAX_SERIES = 12
/** The automatic bucket keeps the answer under this many points. */
export const AUTO_POINTS = 500

const MINUTE = 60_000
const SPANS: ReadonlyArray<readonly [Bucket, number]> = [
  ['minute', MINUTE],
  ['hour', 60 * MINUTE],
  ['day', 24 * 60 * MINUTE],
  ['week', 7 * 24 * 60 * MINUTE],
  ['month', 28 * 24 * 60 * MINUTE],
  ['quarter', 90 * 24 * 60 * MINUTE],
  ['year', 365 * 24 * 60 * MINUTE],
]

/** The finest bucket that keeps a range under {@link AUTO_POINTS} points. */
export function autoBucket(spanMs: number): Bucket {
  for (const [bucket, length] of SPANS) {
    if (spanMs / length < AUTO_POINTS) return bucket
  }
  return 'year'
}

/** The window a preset covers, counted back from now. Undefined for "all". */
export function rangeWindow(
  range: ChartRange | undefined,
  now: Date,
): { from: Date; to: Date } | undefined {
  if (!range) return undefined
  const back = (days: number, months: number, years: number) => {
    const from = new Date(now)
    from.setUTCFullYear(from.getUTCFullYear() - years)
    from.setUTCMonth(from.getUTCMonth() - months)
    from.setUTCDate(from.getUTCDate() - days)
    return { from, to: now }
  }
  switch (range.preset) {
    case 'day':
      return back(1, 0, 0)
    case 'week':
      return back(7, 0, 0)
    case 'month':
      return back(0, 1, 0)
    case 'year':
      return back(0, 0, 1)
    case 'custom': {
      const from = new Date(range.from ?? '')
      const to = new Date(range.to ?? '')
      if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return undefined
      return { from, to }
    }
    default:
      return undefined
  }
}

/** The view's filter with the time range of the date axis added. */
export function withRange(
  base: Filter | undefined,
  fieldId: string,
  dateOnly: boolean,
  window: { from: Date; to: Date } | undefined,
): Filter | undefined {
  if (!window) return base
  const text = (d: Date) => (dateOnly ? d.toISOString().slice(0, 10) : d.toISOString())
  const args: Filter[] = [
    { operator: 'gte', fieldId, value: text(window.from) },
    { operator: 'lte', fieldId, value: text(window.to) },
  ]
  if (base) args.push(base)
  return { operator: 'and', args }
}

/** What the chart knows about a field of the table. */
export interface AxisField {
  id: string
  name: string
  type: string
  options?: Record<string, unknown>
}

// The field-type questions of the chart are answered by lib/fieldTypes.
export {
  canSplitBy as isSplitField,
  isDayOnly as isDayField,
  isNumeric as isNumberField,
  isTemporal as isDateField,
}

export function isXField(f: AxisField): boolean {
  return isTemporal(f) || f.type === 'singleSelect'
}

export interface Formatting {
  locale: string
  timeZone: string
  /** Words of the chart, from the catalogue. */
  empty: string
  other: string
  quarter: string
  weekOf: string
  /** For a checkbox axis. */
  yes?: string
  no?: string
}

function optionName(field: AxisField, id: unknown): string | undefined {
  const list = field.options?.options
  if (!Array.isArray(list)) return undefined
  for (const o of list as Array<{ id?: string; name?: string }>) {
    if (o.id === id) return o.name
  }
  return undefined
}

/** The label of one group value on an axis or a legend. */
export function formatValue(
  field: AxisField,
  value: unknown,
  bucket: Bucket | undefined,
  f: Formatting,
): string {
  if (value === null || value === undefined || value === '') return f.empty
  if (isTemporal(field) && typeof value === 'string' && bucket) {
    const at = new Date(isDayOnly(field) ? `${value}T00:00:00Z` : value)
    if (Number.isNaN(at.getTime())) return value
    const timeZone = isDayOnly(field) ? 'UTC' : f.timeZone
    const format = (o: Intl.DateTimeFormatOptions) =>
      new Intl.DateTimeFormat(f.locale, { timeZone, ...o }).format(at)
    switch (bucket) {
      case 'minute':
      case 'hour':
        return format({ dateStyle: 'short', timeStyle: 'short' })
      case 'day':
        return format({ dateStyle: 'medium' })
      case 'week':
        return `${f.weekOf} ${format({ dateStyle: 'medium' })}`
      case 'month':
        return format({ month: 'short', year: 'numeric' })
      case 'quarter': {
        const parts = new Intl.DateTimeFormat('en', { timeZone, month: 'numeric', year: 'numeric' })
          .formatToParts(at)
          .reduce<Record<string, string>>((all, p) => {
            all[p.type] = p.value
            return all
          }, {})
        const quarter = Math.floor((Number(parts.month) - 1) / 3) + 1
        return `${f.quarter}${quarter} ${parts.year}`
      }
      default:
        return format({ year: 'numeric' })
    }
  }
  if (field.type === 'singleSelect') return optionName(field, value) ?? String(value)
  if (typeof value === 'boolean') return (value ? f.yes : f.no) ?? String(value)
  return String(value)
}

export interface ChartSeries {
  /** Tells series apart where two have the same name. */
  key: string
  name: string
  /** The y axis number this series is, an index into the settings' y list. */
  metric: number
  values: Array<number | null>
}

export interface ChartData {
  points: Array<{ key: string; label: string }>
  series: ChartSeries[]
  /** True when series were folded into "other". */
  folded: boolean
}

function numeric(v: unknown): number | null {
  if (v === null || v === undefined) return null
  // A number with more digits than a float holds, such as many an average,
  // arrives as its text behind a mark (api/exact.ts).
  const n = typeof v === 'number' ? v : Number(typeof v === 'string' ? numberToText(v) : v)
  return Number.isFinite(n) ? n : null
}

interface Cell {
  count: number
  metrics: Array<number | null>
  /** A group too small to show a number about reduced personal data. */
  hidden?: boolean
}

/** Combines the same number of several groups into one, as the server does for the table of a shared chart. */
function merge(op: Operator, i: number, cells: Cell[]): number | null {
  let total = 0
  let weight = 0
  let best: number | null = null
  let seen = false
  for (const c of cells) {
    if (op === 'count') {
      total += c.count
      seen = true
      continue
    }
    const v = c.metrics[i] ?? null
    if (v === null) continue
    seen = true
    if (op === 'sum') total += v
    else if (op === 'average') {
      total += v * c.count
      weight += c.count
    } else if (op === 'min') best = best === null ? v : Math.min(best, v)
    else best = best === null ? v : Math.max(best, v)
  }
  if (!seen) return null
  if (op === 'average') return weight === 0 ? null : total / weight
  if (op === 'min' || op === 'max') return best
  return total
}

/**
 * Lays the groups out as points along the x axis and series: one series per
 * number, or per split value and number. At most twelve split values are kept,
 * the ones with the most records; the rest is summed as "other".
 */
export function buildChart(
  groups: readonly AggregateGroupAnswer[],
  settings: ChartSettings,
  x: AxisField,
  split: AxisField | undefined,
  metricFields: ReadonlyArray<AxisField | undefined>,
  bucket: Bucket | undefined,
  fmt: Formatting,
): ChartData {
  const points: ChartData['points'] = []
  const pointIndex = new Map<string, number>()
  const cells = new Map<string, Map<string, Cell>>() // series name -> point key -> cell
  const totals = new Map<string, number>()
  const order: string[] = []
  for (const g of groups) {
    const values = g.values ?? []
    const key = values[0] === null || values[0] === undefined ? '' : String(values[0])
    if (!pointIndex.has(key)) {
      pointIndex.set(key, points.length)
      points.push({ key, label: formatValue(x, values[0], bucket, fmt) })
    }
    const name = split ? formatValue(split, values[1], undefined, fmt) : ''
    if (!cells.has(name)) {
      cells.set(name, new Map())
      order.push(name)
    }
    const metrics = (g.metrics ?? []).map(numeric)
    cells.get(name)?.set(key, { count: g.count, metrics, hidden: g.countHidden })
    totals.set(name, (totals.get(name) ?? 0) + g.count)
  }
  // The group without a date comes last from the server; keep it last.
  const ranked = [...order].sort((a, b) => (totals.get(b) ?? 0) - (totals.get(a) ?? 0))
  const folded = ranked.length > MAX_SERIES
  const kept = folded ? ranked.slice(0, MAX_SERIES) : ranked
  const rest = folded ? ranked.slice(MAX_SERIES) : []
  const names = folded ? [...kept, fmt.other] : kept
  const series: ChartSeries[] = []
  const many = settings.y.length > 1
  for (const name of names) {
    settings.y.forEach((m, i) => {
      const values = points.map((p) => {
        const parts: Cell[] = []
        let hidden = false
        const sources = name === fmt.other && folded ? rest : [name]
        for (const s of sources) {
          const c = cells.get(s)?.get(p.key)
          if (c?.hidden) hidden = true
          else if (c) parts.push(c)
        }
        if (parts.length === 0) return m.operator === 'count' && !hidden ? 0 : null
        return merge(m.operator, i, parts)
      })
      const label = metricLabel(m, metricFields[i])
      series.push({
        key: `${name}\u0000${i}`,
        name: !name ? label : many ? `${name} · ${label}` : name,
        metric: i,
        values,
      })
    })
  }
  return { points, series, folded }
}

export function metricLabel(m: ChartMetric, field: AxisField | undefined): string {
  return m.operator === 'count' ? 'count' : `${m.operator}(${field?.name ?? ''})`
}

export interface Extremes {
  highest?: { series: string; point: string; value: number }
  lowest?: { series: string; point: string; value: number }
}

/** The highest and the lowest point over all series, for the text summary. */
export function extremes(data: ChartData): Extremes {
  const out: Extremes = {}
  for (const s of data.series) {
    s.values.forEach((value, i) => {
      if (value === null) return
      const point = data.points[i]?.label ?? ''
      if (!out.highest || value > out.highest.value) out.highest = { series: s.name, point, value }
      if (!out.lowest || value < out.lowest.value) out.lowest = { series: s.name, point, value }
    })
  }
  return out
}

/** A y axis from zero (or below) to a round number above the data. */
export function niceScale(
  min: number,
  max: number,
  ticks = 5,
): { min: number; max: number; ticks: number[] } {
  const low = Math.min(0, min)
  const high = Math.max(0, max)
  if (low === high) return { min: 0, max: 1, ticks: [0, 1] }
  const rough = (high - low) / ticks
  const magnitude = 10 ** Math.floor(Math.log10(rough))
  const step = ([1, 2, 2.5, 5, 10].map((m) => m * magnitude).find((s) => s >= rough) ??
    rough) as number
  const start = Math.floor(low / step) * step
  const end = Math.ceil(high / step) * step
  const out: number[] = []
  for (let v = start; v <= end + step / 2; v += step) out.push(Number(v.toPrecision(12)))
  return { min: start, max: end, ticks: out }
}

export interface ChartTable {
  headers: Array<{ key: string; label: string }>
  rows: Array<{ key: string; cells: Array<{ key: string; text: string }> }>
}

/** The table that is the text alternative of the chart: one row per point. */
export function chartTable(data: ChartData, xName: string): ChartTable {
  const headers = [
    { key: 'x', label: xName },
    ...data.series.map((s) => ({ key: s.key, label: s.name })),
  ]
  const rows = data.points.map((p, i) => ({
    key: p.key,
    cells: [
      { key: 'x', text: p.label },
      ...data.series.map((s) => {
        const v = s.values[i]
        return {
          key: s.key,
          text: v === null || v === undefined ? '' : String(Number(v.toPrecision(12))),
        }
      }),
    ],
  }))
  return { headers, rows }
}

/** CSV of the table, quoted by RFC 4180; text that a spreadsheet would run as a formula is defused. */
export function toCsv(table: ChartTable): string {
  const headers = table.headers.map((h) => h.label)
  const rows = table.rows.map((r) => r.cells.map((c) => c.text))
  const cell = (text: string) => {
    const safe = /^[=+\-@\t\r]/.test(text) && Number.isNaN(Number(text)) ? `'${text}` : text
    return /[",\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
  }
  return `${[headers, ...rows].map((r) => r.map(cell).join(',')).join('\r\n')}\r\n`
}
