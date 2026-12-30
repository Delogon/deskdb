// biome-ignore-all lint/a11y/noRedundantRoles: the table elements are restyled with display block and absolute positioning for virtualisation, which drops their implicit table roles in some browsers, so the ARIA grid roles are explicit
// biome-ignore-all lint/a11y/noNoninteractiveElementToInteractiveRole: a table element carries the ARIA grid pattern (role grid and gridcell are allowed on table and td)
// biome-ignore-all lint/a11y/useFocusableInteractive: the grid cells are focusable through a roving tabindex that is set per cell, not as a literal
import type { VirtualItem } from '@tanstack/react-virtual'
import type { RefObject } from 'react'
import { ADD_COLUMN_WIDTH, GUTTER_WIDTH, HEADER_HEIGHT } from './gridMetrics.ts'
import { FieldTypeIcon } from './icons.tsx'
import type { GridColumn, GridLabels, GridRow } from './types.ts'
import type { ColumnDragState } from './useColumnDrag.ts'
import type { ResizeState } from './useColumnSizing.ts'

export interface GridHeaderProps {
  allSelected: boolean
  rows: readonly GridRow[]
  columns: readonly GridColumn[]
  virtualColumns: readonly VirtualItem[]
  pinnedCount: number
  resizing: ResizeState | null
  draggingCol: ColumnDragState | null
  totalColumnsWidth: number
  labels: GridLabels
  scrollRef: RefObject<HTMLElement | null>
  onSelectionChange?: (ids: Set<string>) => void
  onHeaderMenu?: (column: GridColumn, rect: DOMRect) => void
  onColumnReorder?: (columnIds: string[]) => void
  onAddColumn?: () => void
  moveColumn: (colIndex: number, delta: -1 | 1) => boolean
  startColumnDrag: (e: React.PointerEvent<HTMLElement>, col: GridColumn, colIndex: number) => void
  startResize: (
    e: React.PointerEvent<HTMLButtonElement>,
    col: GridColumn,
    colIndex: number,
    initialWidth: number,
  ) => void
  autoFitColumn: (col: GridColumn) => void
  handleResizeKeyDown: (e: React.KeyboardEvent, col: GridColumn, currentWidth: number) => void
  tabLeaves?: boolean
}

/** The sticky header row: select-all gutter, column headers and the add-column button. */
export function GridHeader({
  allSelected,
  rows,
  columns,
  virtualColumns,
  pinnedCount,
  resizing,
  draggingCol,
  totalColumnsWidth,
  labels,
  scrollRef,
  onSelectionChange,
  onHeaderMenu,
  onColumnReorder,
  onAddColumn,
  moveColumn,
  startColumnDrag,
  startResize,
  autoFitColumn,
  handleResizeKeyDown,
  tabLeaves,
}: GridHeaderProps) {
  const tabIndex = tabLeaves ? -1 : undefined
  return (
    <thead
      role="rowgroup"
      className="sticky top-0 z-50 block border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
      style={{ height: HEADER_HEIGHT }}
    >
      <tr role="row" aria-rowindex={1} className="relative flex h-full">
        {/* Row gutter header */}
        <th
          role="columnheader"
          scope="col"
          aria-colindex={1}
          className="sticky left-0 z-30 flex shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-0 font-normal"
          style={{ width: GUTTER_WIDTH }}
        >
          {onSelectionChange ? (
            <input
              type="checkbox"
              tabIndex={tabIndex}
              checked={allSelected}
              aria-label="Select all records"
              onChange={(e) => {
                if (e.target.checked) {
                  onSelectionChange(new Set(rows.map((r) => r.id)))
                } else {
                  onSelectionChange(new Set())
                }
              }}
              className="size-6 cursor-pointer rounded accent-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            />
          ) : (
            <span className="text-xs font-medium text-[var(--db-text-muted)]">#</span>
          )}
        </th>

        {/* Virtualized column headers */}
        {virtualColumns.map((vCol) => {
          const col = columns[vCol.index]
          if (!col) return null
          const pinned = vCol.index < pinnedCount
          const isResizingThis = resizing?.columnId === col.id
          const isDraggingThis = draggingCol?.columnId === col.id
          const isDropBefore =
            draggingCol !== null &&
            draggingCol.toIndex === vCol.index &&
            draggingCol.fromIndex > vCol.index
          const isDropAfter =
            draggingCol !== null &&
            draggingCol.toIndex === vCol.index &&
            draggingCol.fromIndex < vCol.index
          return (
            <th
              key={col.id}
              scope="col"
              aria-colindex={vCol.index + 2}
              data-grid-header={col.id}
              data-grid-pinned={pinned || undefined}
              onPointerDown={(e) => startColumnDrag(e, col, vCol.index)}
              onContextMenu={(e) => {
                if (!onHeaderMenu) return
                e.preventDefault()
                onHeaderMenu(col, e.currentTarget.getBoundingClientRect())
              }}
              className={`group/col flex h-full items-center border-r border-[var(--db-border)] px-2.5 text-left text-xs font-medium select-none transition-colors ${pinned ? 'sticky z-20 shrink-0' : 'absolute top-0'} ${
                onColumnReorder ? 'cursor-grab active:cursor-grabbing' : ''
              } ${
                isDraggingThis
                  ? 'opacity-50 bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                  : isResizingThis
                    ? 'bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                    : 'bg-[var(--db-surface-subtle)] text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)]'
              }`}
              style={{
                left: GUTTER_WIDTH + vCol.start,
                width: vCol.size,
              }}
            >
              {isDropBefore ? (
                <span
                  aria-hidden="true"
                  className="pointer-events-none absolute top-0 left-0 z-40 h-full w-0.5 bg-[var(--db-accent)]"
                />
              ) : null}
              {isDropAfter ? (
                <span
                  aria-hidden="true"
                  className="pointer-events-none absolute top-0 right-0 z-40 h-full w-0.5 bg-[var(--db-accent)]"
                />
              ) : null}

              <div className="flex min-w-0 flex-1 items-center gap-1.5 pr-1">
                <FieldTypeIcon type={col.type} />
                <span
                  className={`truncate text-[var(--db-text)] ${
                    col.isPrimary ? 'font-semibold' : 'font-medium'
                  }`}
                  title={col.description || col.name}
                >
                  {col.name}
                </span>
                {col.converting ? (
                  <span
                    role="status"
                    title={col.converting.label}
                    className="inline-flex shrink-0 items-center gap-1 rounded bg-[var(--db-accent-soft)] px-1 text-[10px] font-medium text-[var(--db-accent)]"
                  >
                    <span
                      aria-hidden="true"
                      className="size-2.5 animate-spin rounded-full border border-current border-t-transparent"
                    />
                    {col.converting.percent !== undefined ? (
                      <span aria-hidden="true">{col.converting.percent}%</span>
                    ) : null}
                    <span className="sr-only">{col.converting.label}</span>
                  </span>
                ) : null}
                {col.required ? (
                  <>
                    <span
                      aria-hidden="true"
                      title="Required"
                      className="shrink-0 text-[var(--db-danger)]"
                    >
                      *
                    </span>
                    <span className="sr-only"> (required)</span>
                  </>
                ) : null}
              </div>

              {onHeaderMenu ? (
                <button
                  type="button"
                  data-column-menu={col.id}
                  tabIndex={tabIndex}
                  aria-label={`Field options for ${col.name}`}
                  aria-keyshortcuts={
                    onColumnReorder ? 'Alt+Shift+ArrowLeft Alt+Shift+ArrowRight' : undefined
                  }
                  onKeyDown={(e) => {
                    if (!e.altKey || (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight')) {
                      return
                    }
                    // Alt+Left and Alt+Right are "Back" and "Forward" in browsers on
                    // Windows and Linux: always swallow them here, also when the move is
                    // refused (first or last column, a save in progress, a locked view).
                    e.preventDefault()
                    // The same keys as on a cell: Alt+Shift+Arrow.
                    if (e.shiftKey && moveColumn(vCol.index, e.key === 'ArrowLeft' ? -1 : 1)) {
                      const id = col.id
                      requestAnimationFrame(() =>
                        scrollRef.current
                          ?.querySelector<HTMLElement>(`[data-column-menu="${id}"]`)
                          ?.focus({ preventScroll: true }),
                      )
                    }
                  }}
                  onClick={(e) => {
                    e.stopPropagation()
                    onHeaderMenu(col, e.currentTarget.getBoundingClientRect())
                  }}
                  className="mr-1 inline-flex size-6 shrink-0 items-center justify-center rounded text-[var(--db-text-muted)] opacity-0 transition-opacity hover:bg-[var(--db-surface-muted)] hover:text-[var(--db-text)] group-hover/col:opacity-100 focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                >
                  <svg
                    width={12}
                    height={12}
                    viewBox="0 0 16 16"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={1.7}
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    aria-hidden="true"
                  >
                    <path d="m4.5 6.5 3.5 3.5 3.5-3.5" />
                  </svg>
                </button>
              ) : null}

              {isResizingThis ? (
                <span
                  aria-hidden="true"
                  className="pointer-events-none absolute -top-0.5 right-2 z-40 rounded bg-[var(--db-accent)] px-1.5 py-0.5 font-mono text-[10px] font-semibold tabular-nums text-[var(--db-accent-text)] shadow-xs"
                >
                  {resizing.width}px
                </span>
              ) : null}

              {/* Discoverable pointer + keyboard + double-click auto-fit resize handle */}
              <button
                type="button"
                data-resize-handle={col.id}
                tabIndex={tabIndex}
                aria-label={`Resize ${col.name}`}
                title="Drag to resize · Double-click to fit"
                onPointerDown={(e) => startResize(e, col, vCol.index, vCol.size)}
                onDoubleClick={(e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  autoFitColumn(col)
                }}
                onKeyDown={(e) => handleResizeKeyDown(e, col, vCol.size)}
                className="group/resize touch-pan-y absolute top-0 -right-3 z-30 flex h-full w-6 cursor-col-resize items-center justify-center bg-transparent p-0 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                <span
                  aria-hidden="true"
                  className={`h-full w-0.5 transition-all ${
                    isResizingThis
                      ? 'w-0.5 bg-[var(--db-accent)] opacity-100'
                      : 'bg-[var(--db-accent)] opacity-0 group-hover/col:opacity-45 group-hover/resize:w-1 group-hover/resize:opacity-100 group-focus-visible/resize:w-1 group-focus-visible/resize:opacity-100'
                  }`}
                />
              </button>
            </th>
          )
        })}

        {onAddColumn ? (
          <th
            scope="col"
            className="absolute top-0 flex h-full items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-0"
            style={{
              left: GUTTER_WIDTH + totalColumnsWidth,
              width: ADD_COLUMN_WIDTH,
            }}
          >
            <button
              type="button"
              onClick={onAddColumn}
              tabIndex={tabIndex}
              aria-label={labels.addColumn}
              title={labels.addColumn}
              className="flex h-full w-full items-center justify-center text-base font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
            >
              <span aria-hidden="true">+</span>
            </button>
          </th>
        ) : null}
      </tr>
    </thead>
  )
}
