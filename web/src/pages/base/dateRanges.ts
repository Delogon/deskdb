// The date ranges a filter offers. Days are text such as 2026-01-31, counted
// from "today" of the workspace's time zone.

export interface DateRange {
  from?: string
  to?: string
}

export const rangePresets = ['today', 'week', 'month', 'thisMonth', 'lastMonth', 'year'] as const
export type RangePreset = (typeof rangePresets)[number]

export function presetRange(preset: RangePreset, today: string): Required<DateRange> {
  const [year = 0, month = 1, day = 1] = today.split('-').map(Number)
  // Months and days outside their bounds roll over, which is what is wanted.
  const date = (y: number, m: number, d: number) =>
    new Date(Date.UTC(y, m - 1, d)).toISOString().slice(0, 10)
  switch (preset) {
    case 'today':
      return { from: today, to: today }
    case 'week':
      return { from: date(year, month, day - 6), to: today }
    case 'month':
      return { from: date(year, month, day - 29), to: today }
    case 'thisMonth':
      return { from: date(year, month, 1), to: date(year, month + 1, 0) }
    case 'lastMonth':
      return { from: date(year, month - 1, 1), to: date(year, month, 0) }
    case 'year':
      return { from: date(year, 1, 1), to: date(year, 12, 31) }
  }
}

/** The preset a range is today, if it is one. */
export function presetOf(range: DateRange, today: string): RangePreset | undefined {
  return rangePresets.find((preset) => {
    const { from, to } = presetRange(preset, today)
    return range.from === from && range.to === to
  })
}
