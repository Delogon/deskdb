import { type GridColumn, getSelectOptions } from '@deskdb/grid'
import { useMemo, useState } from 'react'
import type { Field } from '../../lib/api/generated'
import type { View } from '../../lib/api/queries'
import { calendarDays, getCalendarWindow, weekStartsOn } from '../../lib/calendar'
import { canStackKanban, isCalendarField, toGridColumn } from '../../lib/fieldTypes'
import { fill, type Messages } from '../../lib/i18n'
import { type ViewConfig, viewConfigFor } from '../../lib/viewConfig'
import { viewRegistry } from './viewRegistry'

const NO_FIELDS: readonly Field[] = []

/** How a field that is converted in the background shows in the grid and its menu. */
function convertingState(
  progress: { rowsDone: number; rowsTotal?: number },
  withPercent: string,
  withoutTotal: string,
): { label: string; percent?: number } {
  const total = progress.rowsTotal
  if (total === undefined || total <= 0) return { label: withoutTotal }
  const percent = Math.min(100, Math.floor((progress.rowsDone / total) * 100))
  return { label: fill(withPercent, { percent }), percent }
}

/** How many records each kanban stack holds, from the group totals; unknown stacks count as empty. */
export function kanbanCounts(
  field: GridColumn | undefined,
  members: readonly { id: string }[] | undefined,
  groups: readonly { values?: unknown[] | null; count: number }[] | null | undefined,
): Map<string, number> {
  const counts = new Map<string, number>()
  if (!field) return counts
  const choices = field.type === 'collaborator' ? (members ?? []) : getSelectOptions(field.options)
  const known = new Set(choices.map(({ id }) => id))
  for (const { values, count } of groups ?? []) {
    const first = values?.[0]
    const key = typeof first === 'string' && known.has(first) ? first : ''
    counts.set(key, (counts.get(key) ?? 0) + count)
  }
  return counts
}

/**
 * What the open view makes of the table: its config as the table supports it,
 * the fields in the view's order as columns, and what the kanban and calendar
 * kinds pick from them. Nothing here fetches.
 */
export function useViewModel({
  fields: tableFields,
  view,
  canWrite,
  locale,
  t,
}: {
  fields?: readonly Field[] | null
  view: View | undefined
  canWrite: boolean
  locale: string
  t: Messages
}) {
  const fields = tableFields ?? NO_FIELDS
  const config = useMemo<ViewConfig>(
    () => viewConfigFor(view?.config, fields),
    [view?.config, fields],
  )
  // A kind this version does not know shows as a grid.
  const kind = view ? (viewRegistry[view.kind] ?? viewRegistry.grid) : undefined

  const hiddenFieldIds = useMemo(
    () => new Set(config.columns?.hidden ?? []),
    [config.columns?.hidden],
  )
  const orderedFields = useMemo(() => {
    const order = config.columns?.order
    if (!order?.length) return fields
    const byId = new Map(fields.map((field) => [field.id, field]))
    const leading = order.flatMap((id) => {
      const field = byId.get(id)
      if (!field) return []
      byId.delete(id)
      return [field]
    })
    return [...leading, ...byId.values()]
  }, [fields, config.columns?.order])

  const allColumns = useMemo<GridColumn[]>(() => {
    const sizes = config.columns?.sizes ?? {}
    return orderedFields.map((field) =>
      toGridColumn(field, {
        readOnly: field.readOnly || !canWrite,
        width: sizes[field.id],
        converting: field.conversion
          ? convertingState(field.conversion, t.fieldConverting, t.fieldConvertingNoTotal)
          : undefined,
      }),
    )
  }, [orderedFields, config.columns?.sizes, canWrite, t.fieldConverting, t.fieldConvertingNoTotal])
  const columns = useMemo(
    () => allColumns.filter((column) => !hiddenFieldIds.has(column.id)),
    [allColumns, hiddenFieldIds],
  )
  const attachmentColumns = useMemo(
    () => allColumns.filter(({ type }) => type === 'attachment'),
    [allColumns],
  )

  // Sorting and grouping, with the groups first.
  const sorts = config.sorts ?? []
  const groups = kind?.grouping ? (config.groups ?? []) : []
  const groupFields = groups.map(({ fieldId }) => fieldId)
  const recordSorts = [...groups, ...sorts.filter((sort) => !groupFields.includes(sort.fieldId))]

  const kanbanFields = view?.kind === 'kanban' ? allColumns.filter(canStackKanban) : []
  const kanbanField =
    kanbanFields.find(({ id }) => id === config.kanban?.stackFieldId) ?? kanbanFields[0]

  const isCalendar = view?.kind === 'calendar'
  const [calendarPosition, setCalendarPosition] = useState<{ viewId: string; date: Date }>()
  const calendarFields = useMemo(
    () => (isCalendar ? allColumns.filter(isCalendarField) : []),
    [allColumns, isCalendar],
  )
  const calendarStart =
    calendarFields.find(({ id }) => id === config.calendar?.startFieldId) ?? calendarFields[0]
  const calendarEnd = calendarFields.find(
    ({ id }) => id !== calendarStart?.id && id === config.calendar?.endFieldId,
  )
  const calendarLayout = config.calendar?.layout ?? 'month'
  const calendarFocus =
    calendarPosition && calendarPosition.viewId === view?.id ? calendarPosition.date : new Date()
  const calendarVisibleDays = isCalendar
    ? calendarDays(calendarFocus, calendarLayout, weekStartsOn(locale))
    : []
  const calendarWindow = calendarStart
    ? getCalendarWindow(calendarStart.id, calendarEnd?.id, calendarVisibleDays)
    : undefined

  return {
    config,
    kind,
    hiddenFieldIds,
    orderedFields,
    allColumns,
    columns,
    attachmentColumns,
    sorts,
    groups,
    recordSorts,
    kanban: {
      field: kanbanField,
      coverField: attachmentColumns.find(({ id }) => id === config.kanban?.coverFieldId),
    },
    calendar: {
      fields: calendarFields,
      start: calendarStart,
      end: calendarEnd,
      layout: calendarLayout,
      focus: calendarFocus,
      days: calendarVisibleDays,
      window: calendarWindow,
      positioned: calendarPosition?.viewId === view?.id,
      setFocus: (date: Date) => view && setCalendarPosition({ viewId: view.id, date }),
    },
    galleryCoverField: attachmentColumns.find(({ id }) => id === config.gallery?.coverFieldId),
  }
}
