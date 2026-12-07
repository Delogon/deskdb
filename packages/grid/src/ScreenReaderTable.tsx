import { useEffect, useMemo, useRef, useState } from 'react'
import { formatClipboardCell } from './clipboard.ts'
import { defaultGridLabels, type GridColumn, type GridProps, type GridRow } from './types.ts'

type ScreenReaderTableProps = Pick<
  GridProps,
  | 'columns'
  | 'rows'
  | 'totalCount'
  | 'users'
  | 'selectedRowIds'
  | 'onSelectionChange'
  | 'onExpandRecord'
  | 'ariaLabel'
  | 'emptyMessage'
  | 'onLoadMore'
  | 'hasMore'
  | 'loadingMore'
  | 'labels'
  | 'screenReaderPageSize'
>

function snapshot(row: GridRow): string {
  return JSON.stringify(row.values)
}

const BUTTON_CLASS =
  'min-h-6 rounded-md border border-[var(--db-border)] px-3 py-1 text-xs font-medium disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * The grid for screen reader users: a plain, paged table of real headers and
 * cells that NVDA, JAWS and VoiceOver read with their table commands. It is
 * not virtualised, so every row on the page exists in the accessibility tree,
 * and a live region summarises what changed when records arrive from realtime.
 * Editing goes through the record drawer, reached by the button of each row.
 */
export function ScreenReaderTable({
  columns,
  rows,
  totalCount,
  users,
  selectedRowIds,
  onSelectionChange,
  onExpandRecord,
  ariaLabel = 'Records',
  emptyMessage = 'No records yet.',
  onLoadMore,
  hasMore = false,
  loadingMore = false,
  labels,
  screenReaderPageSize = 25,
}: ScreenReaderTableProps) {
  const a11yLabels = labels?.a11y ?? defaultGridLabels.a11y
  const expandRecordLabel = labels?.expandRecord ?? defaultGridLabels.expandRecord
  const pageSize = Math.max(1, screenReaderPageSize)
  const [page, setPage] = useState(0)
  const [announcement, setAnnouncement] = useState('')
  const pendingNext = useRef(false)
  const previous = useRef<Map<string, string> | null>(null)

  const pages = Math.max(1, Math.ceil(rows.length / pageSize))
  const current = Math.min(page, pages - 1)
  const start = current * pageSize
  const visible = rows.slice(start, start + pageSize)
  const total = Math.max(totalCount ?? rows.length, rows.length)
  const canNext = current < pages - 1 || hasMore

  useEffect(() => {
    if (page > pages - 1) setPage(pages - 1)
  }, [page, pages])

  // Next at the end of the loaded records loads more first, then moves on.
  useEffect(() => {
    if (pendingNext.current && current < pages - 1) {
      pendingNext.current = false
      setPage(current + 1)
    }
  }, [current, pages])

  // Summarise changes between renders so a screen reader hears them once,
  // coalesced, instead of every cell that changed.
  useEffect(() => {
    const next = new Map(rows.map((row) => [row.id, snapshot(row)]))
    const before = previous.current
    previous.current = next
    if (!before) return
    let added = 0
    let updated = 0
    let removed = 0
    for (const [id, value] of next) {
      const old = before.get(id)
      if (old === undefined) added += 1
      else if (old !== value) updated += 1
    }
    for (const id of before.keys()) if (!next.has(id)) removed += 1
    if (!added && !updated && !removed) return
    const timer = setTimeout(
      () => setAnnouncement(a11yLabels.recordsChanged(added, updated, removed)),
      400,
    )
    return () => clearTimeout(timer)
  }, [rows, a11yLabels])

  const primary = useMemo(() => columns.findIndex((col) => col.isPrimary), [columns])
  const rowHeaderIndex = Math.max(primary, 0)

  const text = (row: GridRow, col: GridColumn): string => {
    const value = row.values[col.id]
    if (col.type === 'checkbox') return value ? a11yLabels.checked : a11yLabels.unchecked
    return formatClipboardCell(value, col, users)
  }

  const allSelected =
    visible.length > 0 &&
    selectedRowIds !== undefined &&
    visible.every((r) => selectedRowIds.has(r.id))

  const changePage = (delta: number) => {
    if (delta > 0 && current >= pages - 1) {
      if (hasMore && !loadingMore) {
        pendingNext.current = true
        onLoadMore?.()
      }
      return
    }
    setPage(Math.max(0, Math.min(pages - 1, current + delta)))
  }

  const cellContent = (row: GridRow, col: GridColumn) => {
    const value = text(row, col)
    return value ? (
      value
    ) : (
      <>
        <span aria-hidden="true">—</span>
        <span className="sr-only">{a11yLabels.empty}</span>
      </>
    )
  }

  return (
    <div data-grid-screen-reader className="flex h-full min-h-0 flex-col bg-[var(--db-surface)]">
      <div className="min-h-0 flex-1 overflow-auto">
        <table aria-label={ariaLabel} className="w-full border-collapse text-sm">
          <caption className="px-3 py-2 text-left text-xs text-[var(--db-text-muted)]">
            {a11yLabels.showing(rows.length ? start + 1 : 0, start + visible.length, total)}
          </caption>
          <thead>
            <tr className="border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]">
              {onSelectionChange ? (
                <th scope="col" className="w-10 px-2 py-2">
                  <input
                    type="checkbox"
                    checked={allSelected}
                    aria-label={a11yLabels.selectAll}
                    onChange={(e) => {
                      const next = new Set(selectedRowIds ?? [])
                      for (const row of visible) {
                        if (e.target.checked) next.add(row.id)
                        else next.delete(row.id)
                      }
                      onSelectionChange(next)
                    }}
                    className="size-6 accent-[var(--db-accent)]"
                  />
                </th>
              ) : null}
              {columns.map((col) => (
                <th
                  key={col.id}
                  scope="col"
                  className="px-3 py-2 text-left text-xs font-semibold text-[var(--db-text)]"
                >
                  {col.name}
                  {col.required ? <span className="sr-only"> (required)</span> : null}
                </th>
              ))}
              {onExpandRecord ? (
                <th scope="col" className="px-3 py-2 text-left text-xs font-semibold">
                  {a11yLabels.actions}
                </th>
              ) : null}
            </tr>
          </thead>
          <tbody>
            {visible.length === 0 ? (
              <tr>
                <td colSpan={columns.length + 2} className="px-3 py-6 text-[var(--db-text-muted)]">
                  {emptyMessage}
                </td>
              </tr>
            ) : (
              visible.map((row, offset) => {
                const number = start + offset + 1
                const selected = selectedRowIds?.has(row.id) ?? false
                return (
                  <tr
                    key={row.id}
                    aria-selected={onSelectionChange ? selected : undefined}
                    className={`border-b border-[var(--db-border-subtle)] ${
                      selected ? 'bg-[var(--db-accent-soft)]' : ''
                    }`}
                  >
                    {onSelectionChange ? (
                      <td className="px-2 py-1">
                        <input
                          type="checkbox"
                          checked={selected}
                          aria-label={a11yLabels.selectRow(number)}
                          onChange={() => {
                            const next = new Set(selectedRowIds ?? [])
                            if (selected) next.delete(row.id)
                            else next.add(row.id)
                            onSelectionChange(next)
                          }}
                          className="size-6 accent-[var(--db-accent)]"
                        />
                      </td>
                    ) : null}
                    {columns.map((col, index) =>
                      index === rowHeaderIndex ? (
                        <th key={col.id} scope="row" className="px-3 py-2 text-left font-medium">
                          {cellContent(row, col)}
                        </th>
                      ) : (
                        <td key={col.id} className="px-3 py-2">
                          {cellContent(row, col)}
                        </td>
                      ),
                    )}
                    {onExpandRecord ? (
                      <td className="px-3 py-1">
                        <button
                          type="button"
                          onClick={() => onExpandRecord(row.id)}
                          className={BUTTON_CLASS}
                        >
                          {expandRecordLabel(number)}
                        </button>
                      </td>
                    ) : null}
                  </tr>
                )
              })
            )}
          </tbody>
        </table>
      </div>
      <nav
        aria-label={a11yLabels.pagination}
        className="flex shrink-0 items-center gap-3 border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 py-2 text-xs"
      >
        <button
          type="button"
          disabled={current === 0}
          onClick={() => changePage(-1)}
          className={BUTTON_CLASS}
        >
          {a11yLabels.previousPage}
        </button>
        <span>{a11yLabels.pageStatus(current + 1, pages)}</span>
        <button
          type="button"
          disabled={!canNext || loadingMore}
          onClick={() => changePage(1)}
          className={BUTTON_CLASS}
        >
          {a11yLabels.nextPage}
        </button>
      </nav>
      <div role="status" aria-live="polite" aria-atomic="true" className="sr-only">
        {announcement}
      </div>
    </div>
  )
}
