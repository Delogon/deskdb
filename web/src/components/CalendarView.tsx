import { formatClipboardCell, type GridColumn, type GridRow } from '@deskdb/grid'
import { ChevronLeft, ChevronRight, Plus } from 'lucide-react'
import { type DragEvent, useEffect, useMemo, useState } from 'react'
import {
  type CalendarLayout,
  type CalendarSettings,
  dateFromValue,
  dayDistance,
  dayKey,
  navigateCalendar,
} from '../lib/calendar'
import { fill, useI18n } from '../lib/i18n'
import type { ScrollPosition } from '../lib/viewLocation'
import { ViewScroller } from './ViewScroller'

const eventDataType = 'application/x-deskdb-calendar-event'
const control =
  'inline-flex min-h-8 items-center justify-center gap-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

interface CalendarViewProps {
  name: string
  rows: readonly GridRow[]
  primary?: GridColumn
  availableFields: readonly GridColumn[]
  startField?: GridColumn
  endField?: GridColumn
  layout: CalendarLayout
  focus: Date
  days: Date[]
  /** Set when the calendar moved by itself to a month that has records. */
  jump?: { from: Date; to: Date }
  locked: boolean
  onSettingsChange: (settings: CalendarSettings) => void
  onFocusChange: (date: Date) => void
  /** Adds a record on a day; without it the calendar adds nothing. */
  onAdd?: (date: Date) => void
  onOpen: (id: string) => void
  onMove: (row: GridRow, days: number) => void
  initialScroll?: ScrollPosition
  onScroll: (position: ScrollPosition) => void
  hasMore?: boolean
  loadingMore: boolean
  onLoadMore: () => void
}

interface CalendarEvent {
  row: GridRow
  start: Date
  end?: Date
}

const narrowQuery = '(max-width: 639px)'

/** True on a phone-width screen, where seven columns do not fit. */
function useNarrow(): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof window.matchMedia === 'function' && window.matchMedia(narrowQuery).matches,
  )
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return
    const query = window.matchMedia(narrowQuery)
    const update = () => setNarrow(query.matches)
    update()
    query.addEventListener('change', update)
    return () => query.removeEventListener('change', update)
  }, [])
  return narrow
}

export function CalendarView({
  name,
  rows,
  primary,
  availableFields,
  startField,
  endField,
  layout,
  focus,
  days,
  jump,
  locked,
  onSettingsChange,
  onFocusChange,
  onAdd,
  onOpen,
  onMove,
  initialScroll,
  onScroll,
  hasMore,
  loadingMore,
  onLoadMore,
}: CalendarViewProps) {
  const { t, locale } = useI18n()
  const [dragging, setDragging] = useState<{ row: GridRow; from: Date }>()
  const [target, setTarget] = useState<string>()
  const today = dayKey(new Date())
  // A phone shows the days that have records as a list, whatever the layout.
  const narrow = useNarrow()
  const agenda = layout === 'agenda' || narrow
  const month = layout === 'month' && !narrow
  const showJump =
    jump !== undefined &&
    focus.getFullYear() === jump.to.getFullYear() &&
    focus.getMonth() === jump.to.getMonth()
  const canMove = startField && !startField.readOnly && !endField?.readOnly
  const fullDate = new Intl.DateTimeFormat(locale, { dateStyle: 'full' })
  const monthTitle = new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric' })
  const weekday = new Intl.DateTimeFormat(locale, { weekday: 'short' })
  const time = new Intl.DateTimeFormat(locale, { timeStyle: 'short' })
  const eventsByDay = useMemo(() => {
    const output = new Map<string, CalendarEvent[]>()
    if (!startField || !days[0]) return output
    for (const row of rows) {
      const start = dateFromValue(row.values[startField.id], startField.type)
      if (!start) continue
      const end = endField && dateFromValue(row.values[endField.id], endField.type)
      const finalDay = end && end >= start ? end : start
      const first = Math.max(0, dayDistance(days[0], start))
      const last = Math.min(days.length - 1, dayDistance(days[0], finalDay))
      for (let index = first; index <= last; index++) {
        const date = days[index]
        if (!date) continue
        const key = dayKey(date)
        let events = output.get(key)
        if (!events) {
          events = []
          output.set(key, events)
        }
        events.push({ row, start, end })
      }
    }
    return output
  }, [days, startField, endField, rows])

  const resetDrag = () => {
    setDragging(undefined)
    setTarget(undefined)
  }

  const dropEvent = (event: DragEvent<HTMLElement>, date: Date) => {
    if (!dragging || event.dataTransfer.getData(eventDataType) !== dragging.row.id) return
    event.preventDefault()
    const offset = dayDistance(dragging.from, date)
    if (offset) onMove(dragging.row, offset)
    resetDrag()
  }

  if (!startField)
    return <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.calendarNeedsDate}</p>

  const apply = (changes: Partial<CalendarSettings>) =>
    onSettingsChange({
      startFieldId: startField.id,
      endFieldId: endField?.id,
      layout,
      ...changes,
    })

  const first = days[0]
  const last = days.at(-1)
  const rangeTitle =
    layout === 'week' && first && last
      ? new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).formatRange(first, last)
      : monthTitle.format(focus)
  const displayedDays = agenda ? days.filter((date) => eventsByDay.has(dayKey(date))) : days

  return (
    <div className="flex h-full flex-col bg-[var(--db-surface-subtle)]">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            className={control}
            aria-label={t.calendarBack}
            onClick={() => onFocusChange(navigateCalendar(focus, layout, -1))}
          >
            <ChevronLeft size={17} aria-hidden="true" />
          </button>
          <button type="button" className={control} onClick={() => onFocusChange(new Date())}>
            {t.calendarToday}
          </button>
          <button
            type="button"
            className={control}
            aria-label={t.calendarForward}
            onClick={() => onFocusChange(navigateCalendar(focus, layout, 1))}
          >
            <ChevronRight size={17} aria-hidden="true" />
          </button>
          <p aria-live="polite" className="px-1 text-sm font-semibold capitalize">
            {rangeTitle}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label={t.calendarLayout}
            className={control}
            value={layout}
            disabled={locked}
            onChange={(event) => apply({ layout: event.target.value as CalendarLayout })}
          >
            <option value="month">{t.calendarMonth}</option>
            <option value="week">{t.calendarWeek}</option>
            <option value="agenda">{t.calendarAgenda}</option>
          </select>
          <label className="flex items-center gap-1 text-xs">
            {t.calendarStart}
            <select
              className={control}
              value={startField.id}
              disabled={locked}
              onChange={(event) =>
                apply({
                  startFieldId: event.target.value,
                  endFieldId: endField?.id === event.target.value ? undefined : endField?.id,
                })
              }
            >
              {availableFields.map((field) => (
                <option key={field.id} value={field.id}>
                  {field.name}
                </option>
              ))}
            </select>
          </label>
          <label className="flex items-center gap-1 text-xs">
            {t.calendarEnd}
            <select
              className={control}
              value={endField?.id ?? ''}
              disabled={locked}
              onChange={(event) => apply({ endFieldId: event.target.value || undefined })}
            >
              <option value="">{t.calendarNoEnd}</option>
              {availableFields
                .filter((field) => field.id !== startField.id)
                .map((field) => (
                  <option key={field.id} value={field.id}>
                    {field.name}
                  </option>
                ))}
            </select>
          </label>
          {hasMore ? (
            <button type="button" className={control} onClick={onLoadMore} disabled={loadingMore}>
              {loadingMore ? t.loading : t.viewLoadMore}
            </button>
          ) : null}
        </div>
      </div>
      {showJump && jump ? (
        <p
          role="status"
          className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2 text-xs text-[var(--db-text-muted)]"
        >
          {fill(t.calendarNoRecordsShowing, {
            from: monthTitle.format(jump.from),
            to: monthTitle.format(jump.to),
          })}
          <button type="button" className={control} onClick={() => onFocusChange(new Date())}>
            {t.calendarBackToToday}
          </button>
        </p>
      ) : null}
      <ViewScroller
        name={name}
        onScroll={onScroll}
        initialScroll={initialScroll}
        hasMore={hasMore}
        loadingMore={loadingMore}
        onLoadMore={onLoadMore}
      >
        {agenda ? (
          <div className="border-b border-[var(--db-border)] px-3 py-2">
            {onAdd ? (
              <button type="button" className={control} onClick={() => onAdd(focus)}>
                <Plus size={14} aria-hidden="true" />
                {t.addRecord}
              </button>
            ) : null}
          </div>
        ) : month ? (
          <div
            aria-hidden="true"
            className="grid min-w-[48rem] grid-cols-7 divide-x divide-[var(--db-border)] border-b border-[var(--db-border)] bg-[var(--db-surface)] text-center text-xs font-medium text-[var(--db-text-muted)]"
          >
            {days.slice(0, 7).map((date) => (
              <span key={dayKey(date)} className="px-2 py-1.5">
                {weekday.format(date)}
              </span>
            ))}
          </div>
        ) : null}
        {displayedDays.length ? (
          <div className={agenda ? 'space-y-2 p-3' : 'grid min-w-[48rem] grid-cols-7'}>
            {displayedDays.map((date) => {
              const key = dayKey(date)
              const dateLabel = fullDate.format(date)
              const events = eventsByDay.get(key) ?? []
              const muted = month && date.getMonth() !== focus.getMonth()
              return (
                <section
                  key={key}
                  aria-label={dateLabel}
                  data-calendar-day={key}
                  data-calendar-layout={layout}
                  onDragOver={(event) => {
                    if (!dragging || !event.dataTransfer.types.includes(eventDataType)) return
                    event.preventDefault()
                    event.dataTransfer.dropEffect = 'move'
                    if (target !== key) setTarget(key)
                  }}
                  onDrop={(event) => dropEvent(event, date)}
                  className={`space-y-1 px-2 py-1.5 ${
                    agenda
                      ? 'rounded-lg border border-[var(--db-border)]'
                      : 'min-h-28 border-r border-b border-[var(--db-border-subtle)]'
                  } ${
                    target === key
                      ? 'bg-[var(--db-accent-soft)]'
                      : muted
                        ? 'bg-[var(--db-surface-subtle)] text-[var(--db-text-muted)]'
                        : 'bg-[var(--db-surface)]'
                  }`}
                >
                  <div className="flex items-center justify-between gap-1">
                    <span
                      aria-current={key === today ? 'date' : undefined}
                      className="rounded px-1 text-xs font-medium aria-[current=date]:bg-[var(--db-accent)] aria-[current=date]:text-[var(--db-accent-text)]"
                    >
                      {agenda
                        ? dateLabel
                        : month
                          ? date.getDate()
                          : `${weekday.format(date)} ${date.getDate()}`}
                    </span>
                    {onAdd ? (
                      <button
                        type="button"
                        className="inline-flex size-6 items-center justify-center rounded text-[var(--db-text-muted)] hover:bg-[var(--db-accent-soft)] hover:text-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                        aria-label={fill(t.calendarAddOn, { date: dateLabel })}
                        onClick={() => onAdd(date)}
                      >
                        <Plus size={14} aria-hidden="true" />
                      </button>
                    ) : null}
                  </div>
                  {events.map(({ row, start, end }) => {
                    const title =
                      (primary && formatClipboardCell(row.values[primary.id], primary).trim()) ||
                      t.viewUntitled
                    const startTime =
                      startField.type === 'dateTime' && dayKey(start) === key
                        ? time.format(start)
                        : ''
                    const endTime =
                      endField?.type === 'dateTime' && end && dayKey(end) === key
                        ? time.format(end)
                        : ''
                    return (
                      <button
                        key={row.id}
                        type="button"
                        draggable={Boolean(canMove)}
                        onDragStart={(event) => {
                          event.dataTransfer.setData(eventDataType, row.id)
                          event.dataTransfer.effectAllowed = 'move'
                          setDragging({ row, from: date })
                        }}
                        onDragEnd={resetDrag}
                        onClick={() => onOpen(row.id)}
                        className={`flex w-full items-center gap-1.5 rounded-md border border-[var(--db-border-subtle)] bg-[var(--db-surface-elevated)] px-2 py-1 text-left text-xs hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
                          dragging?.row.id === row.id ? 'opacity-55' : ''
                        }`}
                        style={
                          row.rowColor
                            ? { borderInlineStart: `3px solid ${row.rowColor}` }
                            : undefined
                        }
                      >
                        {startTime || endTime ? (
                          <span className="shrink-0 text-[var(--db-text-muted)]">
                            {[startTime, endTime].filter(Boolean).join(' – ')}
                          </span>
                        ) : null}
                        <span className="truncate" title={title}>
                          {title}
                        </span>
                      </button>
                    )
                  })}
                </section>
              )
            })}
          </div>
        ) : (
          <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.calendarNoEvents}</p>
        )}
      </ViewScroller>
    </div>
  )
}
