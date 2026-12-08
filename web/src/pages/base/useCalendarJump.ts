import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import type { Filter } from '../../lib/api/generated'
import { calendarNearestOptions } from '../../lib/api/viewData'
import { dateFromValue, dayKey, monthStart, nearestRecordMonth } from '../../lib/calendar'

/**
 * A calendar opens on today's month. When that month shows no record and the
 * person has not picked a month, this finds the nearest month that has one
 * (the next upcoming, else the latest past), moves there once and reports
 * where it came from, so the calendar can say so and offer the way back.
 */
export function useCalendarJump(input: {
  viewId?: string
  tableId?: string
  /** True while the calendar waits to see whether its first month is empty. */
  active: boolean
  startField?: { id: string; type: string }
  filter?: Filter
  search?: string
  searchFieldIds?: string[]
  setFocus: (date: Date) => void
}) {
  const { viewId, tableId, active, startField, filter, search, searchFieldIds, setFocus } = input
  const [jump, setJump] = useState<{ viewId: string; from: Date; to: Date }>()
  const done = useRef<string>(undefined)
  const first = monthStart(new Date())
  const firstTime = first.getTime()
  const from = startField?.type === 'date' ? dayKey(first) : first.toISOString()
  const probe = (direction: 'upcoming' | 'past') =>
    calendarNearestOptions({
      tableId: tableId ?? '',
      fieldId: startField?.id ?? '',
      from,
      direction,
      filter,
      search,
      searchFieldIds,
    })
  const enabled = active && Boolean(tableId && startField && viewId) && done.current !== viewId
  const upcoming = useQuery({ ...probe('upcoming'), enabled })
  const past = useQuery({ ...probe('past'), enabled })
  const settled = !upcoming.isPending && !past.isPending

  useEffect(() => {
    if (!enabled || !settled || !startField || !viewId) return
    done.current = viewId
    const target = nearestRecordMonth(
      dateFromValue(upcoming.data, startField.type),
      dateFromValue(past.data, startField.type),
    )
    if (!target || target.getTime() === firstTime) return
    setJump({ viewId, from: new Date(firstTime), to: target })
    setFocus(target)
  }, [enabled, settled, startField, viewId, upcoming.data, past.data, firstTime, setFocus])

  return jump && jump.viewId === viewId ? { from: jump.from, to: jump.to } : undefined
}
