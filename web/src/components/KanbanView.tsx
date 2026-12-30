import {
  formatClipboardCell,
  type GridColumn,
  type GridRow,
  type GridUser,
  getSelectOptions,
} from '@deskdb/grid'
import { ArrowRightLeft, ChevronRight, Plus } from 'lucide-react'
import { type DragEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { fill, useI18n } from '../lib/i18n'
import type { ScrollPosition } from '../lib/viewLocation'
import { AttachmentCoverPicker } from './AttachmentField'
import { FieldValue, isEmptyValue } from './FieldValue'
import { ViewScroller } from './ViewScroller'

const recordDataType = 'application/x-deskdb-kanban-record'
const emptyStack = ''
const control =
  'rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 py-1.5 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

interface MoveMenuProps {
  title: string
  lanes: readonly { id: string; name: string }[]
  current: string
  onMove: (value: string | null) => void
}

/** Moves a card to another stack without dragging: a button that lists the other stacks. */
function MoveMenu({ title, lanes, current, onMove }: MoveMenuProps) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!open) return
    const dismissOutside = (event: PointerEvent) => {
      if (event.target instanceof Node && !ref.current?.contains(event.target)) setOpen(false)
    }
    const dismissOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        trigger.current?.focus()
      }
    }
    window.addEventListener('pointerdown', dismissOutside)
    window.addEventListener('keydown', dismissOnEscape)
    return () => {
      window.removeEventListener('pointerdown', dismissOutside)
      window.removeEventListener('keydown', dismissOnEscape)
    }
  }, [open])
  return (
    <div ref={ref} className="relative shrink-0">
      <button
        ref={trigger}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={fill(t.kanbanMoveCard, { name: title })}
        title={t.kanbanMoveTo}
        onClick={() => setOpen(!open)}
        className="inline-flex size-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] max-sm:size-11"
      >
        <ArrowRightLeft size={14} aria-hidden="true" />
      </button>
      {open ? (
        <div
          role="menu"
          aria-label={t.kanbanMoveTo}
          className="absolute right-0 z-30 mt-1 min-w-44 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1 shadow-lg"
        >
          {lanes
            .filter(({ id }) => id !== current)
            .map((lane) => (
              <button
                key={lane.id}
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpen(false)
                  onMove(lane.id || null)
                }}
                className="flex min-h-8 w-full items-center rounded-md px-2 text-left text-xs hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] max-sm:min-h-11"
              >
                <span className="truncate">{lane.name}</span>
              </button>
            ))}
        </div>
      ) : null}
    </div>
  )
}

interface KanbanViewProps {
  name: string
  fields: readonly GridColumn[]
  displayFields: readonly GridColumn[]
  groupBy?: GridColumn
  rows: readonly GridRow[]
  users?: readonly GridUser[]
  counts: ReadonlyMap<string, number>
  locked: boolean
  /** Without it the board has no bar above it, and no choice of what to stack by. */
  onGroupByChange?: (id: string) => void
  onMove: (id: string, value: string | null) => void
  /** Adds a record to a stack; without it the board adds nothing. */
  onAdd?: (value: string | null) => void
  onOpen: (id: string) => void
  renderCover?: (row: GridRow) => ReactNode
  coverFieldId?: string
  onCoverChange?: (id?: string) => void
  initialScroll?: ScrollPosition
  onScroll: (position: ScrollPosition) => void
  hasMore?: boolean
  loadingMore: boolean
  onLoadMore: () => void
}

export function KanbanView({
  name,
  fields,
  displayFields,
  groupBy,
  rows,
  users,
  counts,
  locked,
  onGroupByChange,
  onMove,
  onAdd,
  onOpen,
  renderCover,
  coverFieldId,
  onCoverChange,
  initialScroll,
  onScroll,
  hasMore,
  loadingMore,
  onLoadMore,
}: KanbanViewProps) {
  const { t } = useI18n()
  const [dragged, setDragged] = useState<string>()
  const [target, setTarget] = useState<string>()
  const primary = fields.find(({ isPrimary }) => isPrimary)
  const cardFields = displayFields.filter((field) => !field.isPrimary && field.id !== groupBy?.id)
  const lanes = useMemo(() => {
    const choices =
      groupBy?.type === 'collaborator'
        ? (users ?? []).map(({ id, name }) => ({ id, name, color: undefined }))
        : getSelectOptions(groupBy?.options)
    return [...choices, { id: emptyStack, name: t.kanbanUncategorized, color: undefined }]
  }, [groupBy, users, t.kanbanUncategorized])
  const grouped = useMemo(() => {
    const byId = new Map<string, GridRow[]>(lanes.map(({ id }) => [id, []]))
    for (const row of rows) {
      const value = groupBy && row.values[groupBy.id]
      const key = typeof value === 'string' && byId.has(value) ? value : emptyStack
      byId.get(key)?.push(row)
    }
    return byId
  }, [groupBy, rows, lanes])

  const resetDrag = () => {
    setDragged(undefined)
    setTarget(undefined)
  }

  const dropCard = (event: DragEvent<HTMLElement>, laneId: string) => {
    const record = event.dataTransfer.getData(recordDataType)
    if (!dragged || record !== dragged) return
    event.preventDefault()
    if (!grouped.get(laneId)?.some(({ id }) => id === record)) onMove(record, laneId || null)
    resetDrag()
  }

  const shownLanes = lanes.filter(
    ({ id }) => id !== emptyStack || (grouped.get(id)?.length ?? 0) > 0 || dragged !== undefined,
  )

  if (!groupBy)
    return <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.kanbanNeedsField}</p>

  return (
    <div className="flex h-full flex-col bg-[var(--db-surface-subtle)]">
      {onGroupByChange ? (
        <div className="flex items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2">
          <label className="flex items-center gap-2 text-xs font-medium">
            {t.kanbanStackBy}
            <select
              className={control}
              disabled={locked}
              value={groupBy.id}
              onChange={(event) => onGroupByChange(event.target.value)}
            >
              {fields
                .filter(({ type }) => type === 'singleSelect' || type === 'collaborator')
                .map(({ id, name }) => (
                  <option key={id} value={id}>
                    {name}
                  </option>
                ))}
            </select>
          </label>
          {onCoverChange ? (
            <AttachmentCoverPicker
              fields={fields.filter(({ type }) => type === 'attachment')}
              fieldId={coverFieldId}
              locked={locked}
              onChange={onCoverChange}
            />
          ) : null}
          {hasMore ? (
            <button type="button" className={control} onClick={onLoadMore} disabled={loadingMore}>
              {loadingMore ? t.loading : t.viewLoadMore}
            </button>
          ) : null}
        </div>
      ) : null}
      <ViewScroller
        name={name}
        initialScroll={initialScroll}
        onScroll={onScroll}
        hasMore={hasMore}
        loadingMore={loadingMore}
        onLoadMore={onLoadMore}
      >
        <div className="flex min-w-max items-start gap-3 p-3">
          {shownLanes.map((lane) => (
            <section
              key={lane.id}
              aria-label={lane.name}
              onDragOver={(event) => {
                if (!dragged || !event.dataTransfer.types.includes(recordDataType)) return
                event.preventDefault()
                event.dataTransfer.dropEffect = 'move'
                if (target !== lane.id) setTarget(lane.id)
              }}
              onDrop={(event) => dropCard(event, lane.id)}
              className={`w-[min(18.5rem,calc(100vw-2.5rem))] shrink-0 rounded-xl border p-2 transition-colors ${
                target === lane.id
                  ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)]'
                  : 'border-[var(--db-border)] bg-[var(--db-surface-muted)]'
              }`}
            >
              <div className="mb-1.5 flex items-center justify-between gap-2 px-1.5 py-1">
                <h2 className="flex min-w-0 items-center gap-2 text-sm font-semibold">
                  <span
                    className="size-2.5 shrink-0 rounded-full bg-[var(--db-text-muted)]"
                    style={{ backgroundColor: lane.color }}
                  />
                  <span className="truncate">{lane.name}</span>
                </h2>
                <span className="text-xs tabular-nums text-[var(--db-text-muted)]">
                  {counts.get(lane.id) ?? grouped.get(lane.id)?.length ?? 0}
                </span>
              </div>

              <div className="space-y-2">
                {(grouped.get(lane.id) ?? []).map((row) => {
                  const title =
                    (primary &&
                      formatClipboardCell(row.values[primary.id], primary, users).trim()) ||
                    t.viewUntitled
                  return (
                    <article
                      key={row.id}
                      draggable={!groupBy.readOnly}
                      onDragEnd={resetDrag}
                      onDragStart={(event) => {
                        event.dataTransfer.setData(recordDataType, row.id)
                        event.dataTransfer.effectAllowed = 'move'
                        setDragged(row.id)
                        setTarget(lane.id)
                      }}
                      className={`space-y-2 rounded-lg border border-[var(--db-border-subtle)] bg-[var(--db-surface-elevated)] px-3 py-2 text-sm shadow-xs ${
                        dragged === row.id ? 'opacity-55' : ''
                      }`}
                      style={
                        row.rowColor
                          ? { borderInlineStart: `3px solid ${row.rowColor}` }
                          : undefined
                      }
                    >
                      {renderCover?.(row)}
                      <div className="flex items-center justify-between gap-1">
                        <button
                          type="button"
                          className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded text-left font-semibold hover:text-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                          onClick={() => onOpen(row.id)}
                        >
                          <span className="truncate">{title}</span>
                          <ChevronRight
                            size={14}
                            className="shrink-0 text-[var(--db-text-muted)]"
                            aria-hidden="true"
                          />
                        </button>
                        {!groupBy.readOnly ? (
                          <MoveMenu
                            title={title}
                            lanes={lanes}
                            current={lane.id}
                            onMove={(value) => onMove(row.id, value)}
                          />
                        ) : null}
                      </div>
                      <dl className="space-y-1">
                        {cardFields.map((field) =>
                          isEmptyValue(row.values[field.id]) ? null : (
                            <div
                              key={field.id}
                              className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] items-center gap-1 text-xs"
                            >
                              <dt
                                className="truncate text-[var(--db-text-muted)]"
                                title={field.name}
                              >
                                {field.name}
                              </dt>
                              <dd className="min-w-0">
                                <FieldValue column={field} row={row} users={users} />
                              </dd>
                            </div>
                          ),
                        )}
                      </dl>
                    </article>
                  )
                })}
              </div>

              {onAdd ? (
                <button
                  type="button"
                  aria-label={fill(t.kanbanAddToStack, { name: lane.name })}
                  disabled={groupBy.readOnly}
                  onClick={() => onAdd(lane.id || null)}
                  className="mt-1 flex min-h-8 w-full items-center gap-1.5 rounded-md px-2 text-xs font-medium text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
                >
                  <Plus size={14} aria-hidden="true" />
                  {t.kanbanAddCard}
                </button>
              ) : null}
            </section>
          ))}
        </div>
      </ViewScroller>
    </div>
  )
}
