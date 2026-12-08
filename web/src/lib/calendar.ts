import type { GridColumn } from '@deskdb/grid'
import type { CalendarWindow } from './api/generated'

export type CalendarLayout = 'month' | 'week' | 'agenda'

export interface CalendarSettings {
  startFieldId: string
  endFieldId?: string
  layout: CalendarLayout
}

const dayMs = 86_400_000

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

export function monthStart(date: Date): Date {
  return new Date(date.getFullYear(), date.getMonth(), 1)
}

/**
 * The month a calendar with nothing to show moves to: the one of the next
 * record on or after the current month, else the one of the latest record
 * before it.
 */
export function nearestRecordMonth(upcoming?: Date, past?: Date): Date | undefined {
  const found = upcoming ?? past
  return found && monthStart(found)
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

type WeekInfoLocale = Intl.Locale & {
  getWeekInfo?: () => { firstDay: number }
  weekInfo?: { firstDay: number }
}

/**
 * The first day of the week for a locale, 0 for Sunday to 6 for Saturday, as
 * Date#getDay counts. It comes from the platform's locale data, so a new
 * language needs no code here. An engine without week info starts the week on
 * Monday for everything but English.
 */
export function weekStartsOn(locale: string): number {
  const info = new Intl.Locale(locale) as WeekInfoLocale
  const week = info.getWeekInfo?.() ?? info.weekInfo
  if (week) return week.firstDay % 7
  return locale.startsWith('en') ? 0 : 1
}
