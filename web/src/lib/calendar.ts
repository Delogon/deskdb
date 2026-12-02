import type { GridColumn } from '@datenbank/grid'
import type { CalendarWindow } from './api/generated'

export type CalendarLayout = 'month' | 'week' | 'agenda'

export interface CalendarSettings {
  startFieldId: string
  endFieldId?: string
  layout: CalendarLayout
}

const dayMs = 86_400_000

export function isCalendarField(field: { type: string }): boolean {
  return field.type === 'date' || field.type === 'dateTime'
}

export function dayKey(date: Date): string {
  const part = (value: number, length = 2) => String(value).padStart(length, '0')
  return `${part(date.getFullYear(), 4)}-${part(date.getMonth() + 1)}-${part(date.getDate())}`
}

export function dayStart(date: Date): Date {
  const start = new Date(date)
  start.setHours(0, 0, 0, 0)
  return start
}

export function addDays(date: Date, count: number): Date {
  const next = new Date(date)
  next.setDate(next.getDate() + count)
  return next
}

export function dayDistance(from: Date, until: Date): number {
  const ordinal = (date: Date) => Date.UTC(date.getFullYear(), date.getMonth(), date.getDate())
  return Math.round((ordinal(until) - ordinal(from)) / dayMs)
}

export function dateFromValue(value: unknown, type: string): Date | undefined {
  if (typeof value !== 'string' || (type === 'date' && !/^\d{4}-\d{2}-\d{2}$/.test(value))) return
  const date = new Date(type === 'date' ? `${value}T00:00:00` : value)
  if (Number.isFinite(date.valueOf())) return date
}

export function dateValue(date: Date, type: string): string {
  return type === 'date' ? dayKey(date) : date.toISOString()
}

export function dateTimeLocal(value: unknown): string {
  const date = dateFromValue(value, 'dateTime')
  if (!date) return ''
  return new Date(date.valueOf() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 23)
}

export function shiftEventDate(
  value: unknown,
  field: GridColumn,
  days: number,
): string | undefined {
  const date = dateFromValue(value, field.type)
  return date ? dateValue(addDays(date, days), field.type) : undefined
}

function startOfWeek(date: Date, weekStart: number) {
  return addDays(dayStart(date), -((date.getDay() - weekStart + 7) % 7))
}

export function calendarDays(focus: Date, layout: CalendarLayout, weekStart: number): Date[] {
  if (layout === 'week') {
    const start = startOfWeek(focus, weekStart)
    return Array.from({ length: 7 }, (_, index) => addDays(start, index))
  }

  const monthStart = new Date(focus.getFullYear(), focus.getMonth(), 1)
  const nextMonth = new Date(focus.getFullYear(), focus.getMonth() + 1, 1)
  const firstDay = layout === 'month' ? startOfWeek(monthStart, weekStart) : monthStart
  const until = layout === 'month' ? startOfWeek(addDays(nextMonth, 6), weekStart) : nextMonth
  return Array.from({ length: dayDistance(firstDay, until) }, (_, index) =>
    addDays(firstDay, index),
  )
}

export function navigateCalendar(focus: Date, layout: CalendarLayout, direction: number): Date {
  if (layout === 'week') return addDays(focus, direction * 7)
  return new Date(focus.getFullYear(), focus.getMonth() + direction, 1)
}

export function getCalendarWindow(
  startFieldId: string,
  endFieldId: string | undefined,
  days: Date[],
): CalendarWindow | undefined {
  const first = days[0]
  const last = days.at(-1)
  if (!first || !last) return
  const until = addDays(last, 1)
  return {
    startFieldId,
    endFieldId,
    fromDate: dayKey(first),
    beforeDate: dayKey(until),
    fromDateTime: first.toISOString(),
    beforeDateTime: until.toISOString(),
  }
}
