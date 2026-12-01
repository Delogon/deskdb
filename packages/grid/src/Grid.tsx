import { type ColumnDef, columnSizingFeature, tableFeatures, useTable } from '@tanstack/react-table'
import {
  observeElementRect,
  type Rect,
  useVirtualizer,
  type Virtualizer,
} from '@tanstack/react-virtual'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { defaultCellRegistry } from './registry.tsx'
import type { CellPosition, GridColumn, GridProps, GridRow } from './types.ts'

const gridFeatures = tableFeatures({
  columnSizingFeature,
})

const GUTTER_WIDTH = 52
const HEADER_HEIGHT = 36
const ADD_COLUMN_WIDTH = 44

export function Grid({
  columns,
  rows,
  totalCount,
  rowHeight = 36,
  defaultColumnWidth = 180,
  cellRegistry = defaultCellRegistry,
  selectedRowIds,
  onSelectionChange,
  onCommitCell,
  onAddRow,
  onAddColumn,
  onColumnResize,
  onLoadMore,
  hasMore = false,
  loadingMore = false,
  ariaLabel = 'Records grid',
  emptyMessage = 'No records yet.',
  addRowLabel = 'Add record',
  addColumnLabel = 'Add field',
  initialRect,
}: GridProps) {
  const scrollRef = useRef<HTMLDivElement>(null)
  const [focused, setFocused] = useState<CellPosition | null>(null)
  const [editing, setEditing] = useState<{
    rowIndex: number
    colIndex: number
    initialInput?: string
  } | null>(null)
  const [widths, setWidths] = useState<Record<string, number>>({})
  const lastSelectedIndex = useRef<number | null>(null)

  const columnDefs = useMemo<ColumnDef<typeof gridFeatures, GridRow, unknown>[]>(
    () =>
      columns.map((col) => ({
        id: col.id,
        header: col.name,
        accessorFn: (row) => row.values[col.id],
        size: widths[col.id] ?? col.width ?? defaultColumnWidth,
      })),
    [columns, widths, defaultColumnWidth],
  )

  const table = useTable({
    features: gridFeatures,
    data: rows as GridRow[],
    columns: columnDefs,
    getRowId: (row) => row.id,
  })

  const tableRows = table.getRowModel().rows
  const leafColumns = table.getAllLeafColumns()

  const getColumnWidth = useCallback(
    (index: number) => {
      const col = columns[index]
      if (!col) return defaultColumnWidth
      return widths[col.id] ?? col.width ?? defaultColumnWidth
    },
    [columns, widths, defaultColumnWidth],
  )

  const observeRect = useCallback(
    (instance: Virtualizer<HTMLDivElement, HTMLElement>, cb: (rect: Rect) => void) =>
      observeElementRect(instance as unknown as Virtualizer<Element, Element>, (rect) => {
        if (initialRect && rect.width === 0 && rect.height === 0) {
          cb(initialRect)
          return
        }
        cb(rect)
      }),
    [initialRect],
  )

  const rowVirtualizer = useVirtualizer({
    count: tableRows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => rowHeight,
    overscan: 8,
    ...(initialRect ? { initialRect, observeElementRect: observeRect } : {}),
  })

  const columnVirtualizer = useVirtualizer({
    horizontal: true,
    count: leafColumns.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: getColumnWidth,
    overscan: 3,
    ...(initialRect ? { initialRect, observeElementRect: observeRect } : {}),
  })

  const virtualRows = rowVirtualizer.getVirtualItems()
  const virtualColumns = columnVirtualizer.getVirtualItems()

  // Trigger loading the next page when the user scrolls near the bottom.
  const lastVirtualRow = virtualRows.at(-1)
  useEffect(() => {
    if (!lastVirtualRow || !hasMore || loadingMore || !onLoadMore) return
    if (lastVirtualRow.index >= tableRows.length - 15) {
      onLoadMore()
    }
  }, [lastVirtualRow, hasMore, loadingMore, onLoadMore, tableRows.length])

  const focusCell = useCallback(
    (rowIndex: number, colIndex: number) => {
      if (tableRows.length === 0 || columns.length === 0) return
      const nextRow = Math.max(0, Math.min(tableRows.length - 1, rowIndex))
      const nextCol = Math.max(0, Math.min(columns.length - 1, colIndex))
      setFocused({ rowIndex: nextRow, colIndex: nextCol })
      rowVirtualizer.scrollToIndex(nextRow, { align: 'auto' })
      columnVirtualizer.scrollToIndex(nextCol, { align: 'auto' })
      requestAnimationFrame(() => {
        const el = scrollRef.current?.querySelector<HTMLElement>(
          `[data-grid-cell="${nextRow}:${nextCol}"]`,
        )
        el?.focus({ preventScroll: true })
      })
    },
    [tableRows.length, columns.length, rowVirtualizer, columnVirtualizer],
  )

  const startEditing = useCallback(
    (rowIndex: number, colIndex: number, initialInput?: string) => {
      const col = columns[colIndex]
      const row = rows[rowIndex]
      if (!col || !row || col.readOnly || !onCommitCell) return
      const plugin = cellRegistry[col.type] ?? cellRegistry.text
      if (!plugin) return
      if (col.type === 'checkbox') {
        onCommitCell(row.id, col.id, !row.values[col.id])
        return
      }
      if (!plugin.editor) return
      setFocused({ rowIndex, colIndex })
      setEditing({ rowIndex, colIndex, initialInput })
    },
    [columns, rows, cellRegistry, onCommitCell],
  )

  const commitEdit = useCallback(
    (
      rowIndex: number,
      colIndex: number,
      value: unknown,
      move: 'down' | 'right' | 'left' | 'none' = 'none',
    ) => {
      const row = rows[rowIndex]
      const col = columns[colIndex]
      setEditing(null)
      if (row && col && onCommitCell && !Object.is(row.values[col.id] ?? null, value ?? null)) {
        onCommitCell(row.id, col.id, value)
      }
      if (move === 'down') {
        focusCell(rowIndex + 1, colIndex)
      } else if (move === 'right') {
        if (colIndex + 1 < columns.length) {
          focusCell(rowIndex, colIndex + 1)
        } else if (rowIndex + 1 < rows.length) {
          focusCell(rowIndex + 1, 0)
        }
      } else if (move === 'left') {
        if (colIndex > 0) {
          focusCell(rowIndex, colIndex - 1)
        } else if (rowIndex > 0) {
          focusCell(rowIndex - 1, columns.length - 1)
        }
      } else {
        focusCell(rowIndex, colIndex)
      }
    },
    [rows, columns, onCommitCell, focusCell],
  )

  const handleCellKeyDown = useCallback(
    (e: React.KeyboardEvent, rowIndex: number, colIndex: number) => {
      if (editing) return
      const col = columns[colIndex]
      const row = rows[rowIndex]
      if (!col || !row) return

      switch (e.key) {
        case 'ArrowDown':
          e.preventDefault()
          focusCell(rowIndex + 1, colIndex)
          return
        case 'ArrowUp':
          e.preventDefault()
          focusCell(rowIndex - 1, colIndex)
          return
        case 'ArrowRight':
          e.preventDefault()
          focusCell(rowIndex, colIndex + 1)
          return
        case 'ArrowLeft':
          e.preventDefault()
          focusCell(rowIndex, colIndex - 1)
          return
        case 'Tab':
          e.preventDefault()
          if (e.shiftKey) {
            if (colIndex > 0) focusCell(rowIndex, colIndex - 1)
            else if (rowIndex > 0) focusCell(rowIndex - 1, columns.length - 1)
          } else {
            if (colIndex + 1 < columns.length) focusCell(rowIndex, colIndex + 1)
            else if (rowIndex + 1 < rows.length) focusCell(rowIndex + 1, 0)
          }
          return
        case 'Home':
          e.preventDefault()
          focusCell(e.metaKey || e.ctrlKey ? 0 : rowIndex, 0)
          return
        case 'End':
          e.preventDefault()
          focusCell(e.metaKey || e.ctrlKey ? rows.length - 1 : rowIndex, columns.length - 1)
          return
        case 'PageDown':
          e.preventDefault()
          focusCell(rowIndex + 15, colIndex)
          return
        case 'PageUp':
          e.preventDefault()
          focusCell(rowIndex - 15, colIndex)
          return
        case 'Enter':
        case 'F2':
          e.preventDefault()
          startEditing(rowIndex, colIndex)
          return
        case ' ':
          if (col.type === 'checkbox') {
            e.preventDefault()
            startEditing(rowIndex, colIndex)
          }
          return
        case 'Delete':
        case 'Backspace': {
          if (col.readOnly || !onCommitCell) return
          e.preventDefault()
          const plugin = cellRegistry[col.type] ?? cellRegistry.text
          onCommitCell(row.id, col.id, plugin?.emptyValue ?? null)
          return
        }
        default:
          // Typing a single printable character opens the editor with that character.
          if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
            if (col.type !== 'checkbox' && !col.readOnly) {
              e.preventDefault()
              startEditing(rowIndex, colIndex, e.key)
            }
          }
      }
    },
    [editing, columns, rows, focusCell, startEditing, onCommitCell, cellRegistry],
  )

  const toggleRowSelection = useCallback(
    (rowIndex: number, shiftKey: boolean) => {
      if (!onSelectionChange) return
      const next = new Set(selectedRowIds ?? [])
      const row = rows[rowIndex]
      if (!row) return

      if (shiftKey && lastSelectedIndex.current !== null) {
        const start = Math.min(lastSelectedIndex.current, rowIndex)
        const end = Math.max(lastSelectedIndex.current, rowIndex)
        for (let i = start; i <= end; i += 1) {
          const item = rows[i]
          if (item) next.add(item.id)
        }
      } else if (next.has(row.id)) {
        next.delete(row.id)
      } else {
        next.add(row.id)
      }
      lastSelectedIndex.current = rowIndex
      onSelectionChange(next)
    },
    [onSelectionChange, selectedRowIds, rows],
  )

  const startResize = useCallback(
    (e: React.PointerEvent, col: GridColumn, currentWidth: number) => {
      e.preventDefault()
      e.stopPropagation()
      const startX = e.clientX
      let latest = currentWidth

      const onMove = (moveEvent: PointerEvent) => {
        latest = Math.max(80, Math.min(800, Math.round(currentWidth + moveEvent.clientX - startX)))
        setWidths((prev) => ({ ...prev, [col.id]: latest }))
        requestAnimationFrame(() => columnVirtualizer.measure())
      }
      const onUp = () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        columnVirtualizer.measure()
        if (latest !== currentWidth) {
          onColumnResize?.(col.id, latest)
        }
      }
      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
    },
    [onColumnResize, columnVirtualizer],
  )

  const totalWidth =
    GUTTER_WIDTH + columnVirtualizer.getTotalSize() + (onAddColumn ? ADD_COLUMN_WIDTH : 0)
  const totalHeight = rowVirtualizer.getTotalSize()
  const allSelected =
    rows.length > 0 && selectedRowIds !== undefined && rows.every((r) => selectedRowIds.has(r.id))

  return (
    <div className="flex h-full min-h-0 flex-col bg-[var(--db-surface)]">
      <div
        ref={scrollRef}
        className="relative flex-1 overflow-auto overscroll-contain outline-none"
      >
        <table
          aria-label={ariaLabel}
          aria-rowcount={(totalCount ?? rows.length) + 1}
          aria-colcount={columns.length + 1}
          className="block border-collapse"
          style={{ width: totalWidth, minHeight: HEADER_HEIGHT + totalHeight }}
        >
          {/* Sticky Header */}
          <thead
            className="sticky top-0 z-20 block border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
            style={{ height: HEADER_HEIGHT }}
          >
            <tr aria-rowindex={1} className="relative flex h-full">
              {/* Row gutter header */}
              <th
                scope="col"
                aria-colindex={1}
                className="sticky left-0 z-30 flex shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-0 font-normal"
                style={{ width: GUTTER_WIDTH }}
              >
                {onSelectionChange ? (
                  <input
                    type="checkbox"
                    checked={allSelected}
                    aria-label="Select all records"
                    onChange={(e) => {
                      if (e.target.checked) {
                        onSelectionChange(new Set(rows.map((r) => r.id)))
                      } else {
                        onSelectionChange(new Set())
                      }
                    }}
                    className="h-3.5 w-3.5 cursor-pointer rounded accent-[var(--db-accent)]"
                  />
                ) : (
                  <span className="text-xs text-[var(--db-text-muted)]">#</span>
                )}
              </th>

              {/* Virtualized column headers */}
              {virtualColumns.map((vCol) => {
                const col = columns[vCol.index]
                if (!col) return null
                return (
                  <th
                    key={col.id}
                    scope="col"
                    aria-colindex={vCol.index + 2}
                    className="absolute top-0 flex h-full items-center justify-between border-r border-[var(--db-border)] px-2.5 text-left text-xs font-medium text-[var(--db-text-muted)] select-none"
                    style={{
                      left: GUTTER_WIDTH + vCol.start,
                      width: vCol.size,
                    }}
                  >
                    <span
                      className="truncate text-[var(--db-text)]"
                      title={col.description || col.name}
                    >
                      {col.name}
                    </span>
                    <button
                      type="button"
                      aria-label={`Resize ${col.name}`}
                      onPointerDown={(e) => startResize(e, col, vCol.size)}
                      className="absolute top-0 right-0 h-full w-1.5 cursor-col-resize hover:bg-[var(--db-accent)]/40 focus-visible:bg-[var(--db-accent)]"
                    />
                  </th>
                )
              })}

              {onAddColumn ? (
                <th
                  scope="col"
                  className="absolute top-0 flex h-full items-center justify-center border-r border-[var(--db-border)] p-0"
                  style={{
                    left: GUTTER_WIDTH + columnVirtualizer.getTotalSize(),
                    width: ADD_COLUMN_WIDTH,
                  }}
                >
                  <button
                    type="button"
                    onClick={onAddColumn}
                    aria-label={addColumnLabel}
                    className="flex h-full w-full items-center justify-center text-base text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
                  >
                    +
                  </button>
                </th>
              ) : null}
            </tr>
          </thead>

          {/* Virtualized Body */}
          <tbody className="relative block" style={{ height: totalHeight }}>
            {rows.length === 0 ? (
              <tr className="block">
                <td className="block px-4 py-8 text-sm text-[var(--db-text-muted)]">
                  {emptyMessage}
                </td>
              </tr>
            ) : (
              virtualRows.map((vRow) => {
                const tableRow = tableRows[vRow.index]
                const row = tableRow?.original
                if (!row) return null
                const isSelected = selectedRowIds?.has(row.id) ?? false
                return (
                  <tr
                    key={row.id}
                    aria-rowindex={vRow.index + 2}
                    aria-selected={isSelected || undefined}
                    className={`absolute left-0 flex w-full border-b border-[var(--db-border-subtle)] ${
                      isSelected
                        ? 'bg-[var(--db-accent-soft)]'
                        : 'hover:bg-[var(--db-surface-hover)]'
                    }`}
                    style={{
                      top: vRow.start,
                      height: vRow.size,
                    }}
                  >
                    {/* Sticky row number / selection gutter */}
                    <td
                      aria-colindex={1}
                      className="sticky left-0 z-10 flex shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-0 text-xs tabular-nums text-[var(--db-text-muted)]"
                      style={{ width: GUTTER_WIDTH }}
                    >
                      {onSelectionChange ? (
                        <label className="flex h-full w-full cursor-pointer items-center justify-center gap-1">
                          <input
                            type="checkbox"
                            checked={isSelected}
                            aria-label={`Select row ${vRow.index + 1}`}
                            onChange={(e) =>
                              toggleRowSelection(vRow.index, (e.nativeEvent as MouseEvent).shiftKey)
                            }
                            className="h-3.5 w-3.5 cursor-pointer rounded accent-[var(--db-accent)]"
                          />
                        </label>
                      ) : (
                        <span>{vRow.index + 1}</span>
                      )}
                    </td>

                    {/* Virtualized cells */}
                    {virtualColumns.map((vCol) => {
                      const col = columns[vCol.index]
                      if (!col) return null
                      const plugin = cellRegistry[col.type] ?? cellRegistry.text
                      const isFocused =
                        focused?.rowIndex === vRow.index && focused?.colIndex === vCol.index
                      const isEditing =
                        editing?.rowIndex === vRow.index && editing?.colIndex === vCol.index
                      const isTabStop =
                        isFocused || (focused === null && vRow.index === 0 && vCol.index === 0)

                      return (
                        <td
                          key={col.id}
                          aria-colindex={vCol.index + 2}
                          data-readonly={col.readOnly || undefined}
                          tabIndex={isTabStop ? 0 : -1}
                          data-grid-cell={`${vRow.index}:${vCol.index}`}
                          onClick={() => {
                            if (!isEditing) {
                              setFocused({ rowIndex: vRow.index, colIndex: vCol.index })
                            }
                          }}
                          onDoubleClick={() => startEditing(vRow.index, vCol.index)}
                          onKeyDown={(e) => handleCellKeyDown(e, vRow.index, vCol.index)}
                          style={{
                            left: GUTTER_WIDTH + vCol.start,
                            width: vCol.size,
                          }}
                          className={`absolute top-0 flex h-full items-center border-r border-[var(--db-border-subtle)] p-0 outline-none ${
                            isEditing
                              ? 'z-10 bg-[var(--db-surface)] ring-2 ring-inset ring-[var(--db-accent)]'
                              : isFocused
                                ? 'z-10 ring-2 ring-inset ring-[var(--db-accent)]'
                                : ''
                          } ${plugin?.align === 'center' ? 'justify-center' : ''}`}
                        >
                          {isEditing && plugin?.editor ? (
                            plugin.editor({
                              value: row.values[col.id],
                              initialInput: editing.initialInput,
                              column: col,
                              row,
                              commit: (val, move) => commitEdit(vRow.index, vCol.index, val, move),
                              cancel: () => {
                                setEditing(null)
                                focusCell(vRow.index, vCol.index)
                              },
                            })
                          ) : (
                            <div className="flex h-full w-full items-center overflow-hidden px-2.5">
                              {plugin?.render({
                                value: row.values[col.id],
                                column: col,
                                row,
                                focused: isFocused,
                                editing: isEditing,
                                commit: (val) => onCommitCell?.(row.id, col.id, val),
                              })}
                            </div>
                          )}
                        </td>
                      )
                    })}
                  </tr>
                )
              })
            )}
          </tbody>
        </table>
      </div>

      {/* Footer / add row bar */}
      <div className="flex h-9 shrink-0 items-center justify-between border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 text-xs text-[var(--db-text-muted)]">
        <div className="flex items-center gap-3">
          {onAddRow ? (
            <button
              type="button"
              onClick={onAddRow}
              className="inline-flex min-h-6 items-center gap-1 rounded px-2 py-0.5 font-medium text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              <span aria-hidden="true">+</span>
              {addRowLabel}
            </button>
          ) : null}
        </div>
        <div className="tabular-nums">
          {totalCount !== undefined
            ? `${rows.length.toLocaleString()} / ${totalCount.toLocaleString()}`
            : rows.length.toLocaleString()}
          {loadingMore ? ' · …' : ''}
        </div>
      </div>
    </div>
  )
}
