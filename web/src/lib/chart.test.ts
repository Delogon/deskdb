import { describe, expect, it } from 'vitest'
import {
  type AxisField,
  autoBucket,
  buildChart,
  type ChartSettings,
  chartTable,
  extremes,
  type Formatting,
  formatValue,
  niceScale,
  rangeWindow,
  toCsv,
  withRange,
} from './chart'

const fmt: Formatting = {
  locale: 'en',
  timeZone: 'Europe/Berlin',
  empty: '(empty)',
  other: 'Other',
  quarter: 'Q',
  weekOf: 'Week of',
}
const when: AxisField = { id: 'w', name: 'Taken', type: 'dateTime' }
const status: AxisField = {
  id: 's',
  name: 'Status',
  type: 'singleSelect',
  options: {
    options: [
      { id: 'a1', name: 'Open' },
      { id: 'b2', name: 'Closed' },
    ],
  },
}
const settings: ChartSettings = { type: 'line', x: { fieldId: 'w' }, y: [{ operator: 'count' }] }

describe('automatic bucket', () => {
  it('keeps the answer under 500 points', () => {
    const hour = 3_600_000
    expect(autoBucket(2 * hour)).toBe('minute')
    expect(autoBucket(24 * hour)).toBe('hour')
    expect(autoBucket(20 * 24 * hour)).toBe('hour')
    expect(autoBucket(30 * 24 * hour)).toBe('day')
    expect(autoBucket(365 * 24 * hour)).toBe('day')
    expect(autoBucket(5 * 365 * 24 * hour)).toBe('week')
    expect(autoBucket(500 * 365 * 24 * hour)).toBe('year')
    for (const days of [1, 7, 31, 365, 3650]) {
      const span = days * 24 * hour
      const unit = autoBucket(span)
      const lengths = {
        minute: 60_000,
        hour: hour,
        day: 24 * hour,
        week: 168 * hour,
        month: 672 * hour,
        quarter: 2160 * hour,
        year: 8760 * hour,
      }
      expect(span / lengths[unit]).toBeLessThan(500)
    }
  })
})

describe('time range', () => {
  const now = new Date('2026-03-15T12:00:00Z')
  it('counts presets back from now', () => {
    expect(rangeWindow({ preset: 'week' }, now)?.from.toISOString()).toBe(
      '2026-03-08T12:00:00.000Z',
    )
    expect(rangeWindow({ preset: 'month' }, now)?.from.toISOString()).toBe(
      '2026-02-15T12:00:00.000Z',
    )
    expect(rangeWindow({ preset: 'year' }, now)?.from.toISOString()).toBe(
      '2025-03-15T12:00:00.000Z',
    )
    expect(rangeWindow({ preset: 'all' }, now)).toBeUndefined()
    expect(
      rangeWindow(
        { preset: 'custom', from: '2026-01-01', to: '2026-02-01' },
        now,
      )?.to.toISOString(),
    ).toBe('2026-02-01T00:00:00.000Z')
    expect(rangeWindow({ preset: 'custom', from: 'x', to: 'y' }, now)).toBeUndefined()
  })
  it('adds the window to the view filter without replacing it', () => {
    const base = { operator: 'eq', fieldId: 's', value: 'a1' }
    const window = rangeWindow({ preset: 'day' }, now)
    const filter = withRange(base, 'w', false, window)
    expect(filter?.operator).toBe('and')
    expect(filter?.args).toHaveLength(3)
    expect(filter?.args?.[2]).toEqual(base)
    expect(withRange(base, 'w', false, undefined)).toBe(base)
    expect(withRange(undefined, 'd', true, window)?.args?.[0]?.value).toBe('2026-03-14')
  })
})

describe('labels', () => {
  it('shows buckets in the time zone of the chart', () => {
    // 23:00 UTC on 28 March is midnight on the 29th in Berlin.
    expect(formatValue(when, '2026-03-28T23:00:00Z', 'day', fmt)).toBe('Mar 29, 2026')
    expect(formatValue(when, '2026-03-28T23:00:00Z', 'month', fmt)).toBe('Mar 2026')
    expect(formatValue(when, '2026-03-28T23:00:00Z', 'quarter', fmt)).toBe('Q1 2026')
    expect(formatValue(when, '2025-12-31T23:00:00Z', 'year', fmt)).toBe('2026')
    expect(formatValue({ ...when, type: 'date' }, '2026-03-29', 'day', fmt)).toBe('Mar 29, 2026')
  })
  it('names select options and empty values', () => {
    expect(formatValue(status, 'b2', undefined, fmt)).toBe('Closed')
    expect(formatValue(status, null, undefined, fmt)).toBe('(empty)')
    expect(formatValue(status, 'gone', undefined, fmt)).toBe('gone')
  })
})

describe('building a chart', () => {
  const group = (x: string, split: string | undefined, count: number, sum?: number) => ({
    values: split === undefined ? [x] : [x, split],
    count,
    metrics: sum === undefined ? [] : [sum],
  })
  it('makes one series for each number', () => {
    const two: ChartSettings = {
      ...settings,
      y: [{ operator: 'count' }, { operator: 'sum', fieldId: 'n' }],
    }
    const data = buildChart(
      [
        { values: ['2026-01-01T00:00:00Z'], count: 3, metrics: [3, 10] },
        { values: ['2026-01-02T00:00:00Z'], count: 0, metrics: [0, null] },
      ],
      two,
      when,
      undefined,
      [undefined, { id: 'n', name: 'Value', type: 'number' }],
      'day',
      fmt,
    )
    expect(data.points).toHaveLength(2)
    expect(data.series.map((s) => s.name)).toEqual(['count', 'sum(Value)'])
    expect(data.series[0]?.values).toEqual([3, 0])
    expect(data.series[1]?.values).toEqual([10, null])
  })
  it('keeps twelve series and sums the rest as other', () => {
    const groups = []
    for (let i = 0; i < 15; i += 1) {
      groups.push(group('2026-01-01T00:00:00Z', `k${i}`, 100 - i))
      groups.push(group('2026-01-02T00:00:00Z', `k${i}`, 1))
    }
    const text: AxisField = { id: 't', name: 'Kind', type: 'text' }
    const data = buildChart(groups, settings, when, text, [undefined], 'day', fmt)
    expect(data.series).toHaveLength(13)
    expect(data.folded).toBe(true)
    const other = data.series[12]
    expect(other?.name).toBe('Other')
    expect(other?.values).toEqual([88 + 87 + 86, 3])
    expect(data.series[0]?.name).toBe('k0')
  })
  it('weights an average of the series folded into other by their records', () => {
    const groups = []
    const avg: ChartSettings = { ...settings, y: [{ operator: 'average', fieldId: 'n' }] }
    for (let i = 0; i < 14; i += 1) groups.push(group('x', `k${i}`, 100 - i, 10))
    groups[12] = group('x', 'k12', 3, 20)
    groups[13] = group('x', 'k13', 1, 40)
    const text: AxisField = { id: 't', name: 'Kind', type: 'text' }
    const data = buildChart(
      groups,
      avg,
      status,
      text,
      [{ id: 'n', name: 'n', type: 'number' }],
      undefined,
      fmt,
    )
    expect(data.series.at(-1)?.values[0]).toBeCloseTo((20 * 3 + 40 * 1) / 4)
  })
  it('finds the highest and the lowest point and lays out the table', () => {
    const data = buildChart(
      [group('a1', undefined, 5), group('b2', undefined, 2)],
      { ...settings, x: { fieldId: 's' } },
      status,
      undefined,
      [undefined],
      undefined,
      fmt,
    )
    const ex = extremes(data)
    expect(ex.highest).toMatchObject({ point: 'Open', value: 5 })
    expect(ex.lowest).toMatchObject({ point: 'Closed', value: 2 })
    const table = chartTable(data, 'Status')
    expect(table.headers.map((h) => h.label)).toEqual(['Status', 'count'])
    expect(table.rows.map((r) => r.cells.map((c) => c.text))).toEqual([
      ['Open', '5'],
      ['Closed', '2'],
    ])
  })
})

describe('scale and csv', () => {
  it('rounds the axis to tidy numbers and includes zero', () => {
    expect(niceScale(3, 97)).toMatchObject({ min: 0, max: 100 })
    expect(niceScale(0, 0)).toMatchObject({ min: 0, max: 1 })
    expect(niceScale(-5, 12).min).toBeLessThan(0)
  })
  it('quotes cells and defuses formulas', () => {
    const csv = toCsv({
      headers: [
        { key: 'x', label: 'Name' },
        { key: 'y', label: 'count' },
      ],
      rows: [
        {
          key: '1',
          cells: [
            { key: 'x', text: 'a,"b"' },
            { key: 'y', text: '-3' },
          ],
        },
        {
          key: '2',
          cells: [
            { key: 'x', text: '=SUM(A1)' },
            { key: 'y', text: '' },
          ],
        },
      ],
    })
    expect(csv).toBe('Name,count\r\n"a,""b""",-3\r\n\'=SUM(A1),\r\n')
  })
})
