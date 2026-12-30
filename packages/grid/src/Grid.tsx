// biome-ignore-all lint/a11y/noRedundantRoles: the table elements are restyled with display block and absolute positioning for virtualisation, which drops their implicit table roles in some browsers, so the ARIA grid roles are explicit
// biome-ignore-all lint/a11y/noNoninteractiveElementToInteractiveRole: a table element carries the ARIA grid pattern (role grid and gridcell are allowed on table and td)
// biome-ignore-all lint/a11y/useFocusableInteractive: the grid cells are focusable through a roving tabindex that is set per cell, not as a literal
import { type ColumnDef, columnSizingFeature, tableFeatures, useTable } from '@tanstack/react-table'
import {
  defaultRangeExtractor,
  observeElementRect,
  type Range,
  type Rect,
  useVirtualizer,
  type Virtualizer,
} from '@tanstack/react-virtual'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { formatClipboardCell } from './clipboard.ts'
import { GridBody } from './GridBody.tsx'
import { GridHeader } from './GridHeader.tsx'
import { GridStatusFooter } from './GridStatusFooter.tsx'
import { GridSummaryBar } from './GridSummaryBar.tsx'
import type { GridBodyEnv } from './gridBodyEnv.ts'
import {
  ADD_COLUMN_WIDTH,
  ADD_ROW_HEIGHT,
  buildGridLayout,
  GUTTER_WIDTH,
  HEADER_HEIGHT,
  MIN_COLUMN_WIDTH,
} from './gridMetrics.ts'
import { defaultCellRegistry } from './plugins.tsx'
import { ScreenReaderTable } from './ScreenReaderTable.tsx'
import {
  type CellPosition,
  defaultGridLabels,
  type GridCellEdit,
  type GridProps,
  type GridRow,
} from './types.ts'
import { useAnnouncer } from './useAnnouncer.ts'
import { type EditingCell, useCellEditing } from './useCellEditing.ts'
import { useColumnDrag } from './useColumnDrag.ts'
import { useColumnSizing } from './useColumnSizing.ts'
import { useFocusCell } from './useFocusCell.ts'
import { useGridKeyboard } from './useGridKeyboard.ts'
import { useGridRange } from './useGridRange.ts'
import { useGridScroll } from './useGridScroll.ts'
import { useRowSelection } from './useRowSelection.ts'

const gridFeatures = tableFeatures({
  columnSizingFeature,
})

/**
 * The records grid. In screen reader mode it renders a paged, non-virtualised
 * table; otherwise the virtualised ARIA grid.
 */
export function Grid(props: GridProps) {
  if (props.screenReaderMode) return <ScreenReaderTable {...props} />
  return <VirtualGrid {...props} />
}

function VirtualGrid({
  columns,
  rows,
  totalCount,
  totalText,
  totalTitle,
  rowHeight = 36,
  summaryColumns,
  onSummaryChange,
  groupHeaders,
  onToggleGroup,
  onAddToGroup,
  frozenColumnCount,
  defaultColumnWidth = 180,
  cellRegistry = defaultCellRegistry,
  users,
  selectedRowIds,
  onSelectionChange,
  onExpandRecord,
  onCommitCell,
  onCommitCells,
  onPasteNewRows,
  onUploadFiles,
  onClipboardError,
  searchTerm,
  onFind,
  onCreateSelectOption,
  searchLinkRecords,
  createLinkRecord,
  onAddRow,
  onAddColumn,
  onColumnResize,
  onColumnReorder,
  onHeaderMenu,
  cellErrors,
  onLoadMore,
  hasMore = false,
  loadingMore = false,
  initialScroll,
  onScrollPositionChange,
  ariaLabel = 'Records grid',
  labels: labelOverrides,
  emptyMessage = 'No records yet.',
  addRowShortcut,
  initialRect,
  onShowKeyboardHelp,
  tabLeaves = false,
}: GridProps) {
  const labels = useMemo(() => ({ ...defaultGridLabels, ...labelOverrides }), [labelOverrides])
  const a11yLabels = labels.a11y
  const scrollRef = useRef<HTMLDivElement>(null)
  const [viewportWidth, setViewportWidth] = useState(initialRect?.width ?? 0)
  const [focused, setFocused] = useState<CellPosition | null>(null)
  const [editing, setEditing] = useState<EditingCell | null>(null)
  const editingRef = useRef(editing !== null)
  editingRef.current = editing !== null
  const { announcement, announce } = useAnnouncer()

  // The column virtualiser is created below the widths it measures; resize
  // handlers reach it through this ref.
  const columnVirtualizerRef = useRef<Virtualizer<HTMLDivElement, HTMLElement> | null>(null)
  const measureColumns = useCallback(() => columnVirtualizerRef.current?.measure(), [])
  const {
    widths,
    widthsRef,
    resizing,
    getColumnWidth,
    autoFitColumn,
    startResize,
    handleResizeKeyDown,
  } = useColumnSizing({ columns, rows, defaultColumnWidth, onColumnResize, measureColumns })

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
  const layout = useMemo(
    () => buildGridLayout(groupHeaders, rows.length),
    [groupHeaders, rows.length],
  )
  const itemCount = layout?.items.length ?? tableRows.length

  const requestedFrozen = frozenColumnCount ?? (columns[0]?.isPrimary ? 1 : 0)
  const { pinnedCount, pinnedWidth } = useMemo(() => {
    const requested = Math.min(Math.max(0, Math.floor(requestedFrozen)), columns.length)
    const total = columns.reduce(
      (sum, col) => sum + (widths[col.id] ?? col.width ?? defaultColumnWidth),
      GUTTER_WIDTH,
    )
    const reserve = viewportWidth > 0 && total > viewportWidth ? MIN_COLUMN_WIDTH : 0
    const available = viewportWidth ? viewportWidth - GUTTER_WIDTH - reserve : defaultColumnWidth
    let width = 0
    let count = 0
    while (count < requested) {
      const col = columns[count]
      if (!col) break
      const next = width + (widths[col.id] ?? col.width ?? defaultColumnWidth)
      if (next > available) break
      width = next
      count += 1
    }
    return { pinnedCount: count, pinnedWidth: width }
  }, [columns, defaultColumnWidth, requestedFrozen, viewportWidth, widths])

  const observeRect = useCallback(
    (instance: Virtualizer<HTMLDivElement, HTMLElement>, cb: (rect: Rect) => void) =>
      observeElementRect(instance as unknown as Virtualizer<Element, Element>, (rect) => {
        const measured = initialRect && rect.width === 0 && rect.height === 0 ? initialRect : rect
        setViewportWidth(measured.width)
        cb(measured)
      }),
    [initialRect],
  )

  const columnRange = useCallback(
    (range: Range) => [
      ...Array.from({ length: pinnedCount }, (_, index) => index),
      ...defaultRangeExtractor(range).filter((index) => index >= pinnedCount),
    ],
    [pinnedCount],
  )

  const rowVirtualizer = useVirtualizer({
    count: itemCount,
    getScrollElement: () => scrollRef.current,
    estimateSize: (index) => {
      const item = layout?.items[index]
      return item && 'group' in item ? (item.group.summaries ? 53 : 33) : rowHeight
    },
    overscan: 8,
    // The sticky header must not cover the focused row (WCAG 2.4.11).
    scrollPaddingStart: HEADER_HEIGHT,
    ...(initialRect ? { initialRect, observeElementRect: observeRect } : {}),
  })

  const columnVirtualizer = useVirtualizer({
    horizontal: true,
    count: leafColumns.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: getColumnWidth,
    overscan: 3,
    rangeExtractor: columnRange,
    scrollPaddingStart: GUTTER_WIDTH + pinnedWidth,
    observeElementRect: observeRect,
    ...(initialRect ? { initialRect } : {}),
  })
  columnVirtualizerRef.current = columnVirtualizer

  // Re-measure column offsets whenever persisted column widths, order, or local
  // resize overrides change so persisted view widths take effect immediately.
  const columnSizeSignature = useMemo(
    () => columns.map((c) => `${c.id}:${widths[c.id] ?? c.width ?? defaultColumnWidth}`).join('|'),
    [columns, widths, defaultColumnWidth],
  )

  // biome-ignore lint/correctness/useExhaustiveDependencies: columnSizeSignature intentionally triggers re-measure
  useLayoutEffect(() => {
    columnVirtualizer.measure()
  }, [columnSizeSignature, columnVirtualizer])

  // biome-ignore lint/correctness/useExhaustiveDependencies: changes to heights or the group rows invalidate the measurements
  useLayoutEffect(() => {
    rowVirtualizer.measure()
  }, [rowHeight, rowVirtualizer, layout])

  const virtualRows = rowVirtualizer.getVirtualItems()
  const virtualColumns = columnVirtualizer.getVirtualItems()
  const lastVirtualRow = virtualRows.at(-1)
  const totalColumnsWidth = columnVirtualizer.getTotalSize()
  const totalWidth = GUTTER_WIDTH + totalColumnsWidth + (onAddColumn ? ADD_COLUMN_WIDTH : 0)
  const totalHeight = rowVirtualizer.getTotalSize()
  const pendingScroll = useGridScroll({
    scrollRef,
    initialScroll,
    hasMore,
    loadingMore,
    onLoadMore,
    lastVirtualRow,
    itemCount,
    totalHeight,
  })

  const announceEdits = (edits: GridCellEdit[]) => {
    if (edits.length > 1) {
      announce(a11yLabels.cellsUpdated(edits.length))
      return
    }
    const edit = edits[0]
    const rowIndex = rows.findIndex((r) => r.id === edit?.rowId)
    const column = columns.find((c) => c.id === edit?.columnId)
    if (!edit || !column || rowIndex < 0) return
    announce(
      a11yLabels.cellUpdated(
        column.name,
        rowIndex + 1,
        formatClipboardCell(edit.value, column, users),
      ),
    )
  }

  const commitGridEdits = (edits: GridCellEdit[]) => {
    if (!edits.length) return
    announceEdits(edits)
    if (onCommitCells) onCommitCells(edits)
    else for (const { rowId, columnId, value } of edits) onCommitCell?.(rowId, columnId, value)
  }

  const gridRange = useGridRange({
    columns,
    rows,
    users,
    cellRegistry,
    scroller: scrollRef,
    canEdit: Boolean(onCommitCells || onCommitCell),
    editing: editing !== null,
    commit: commitGridEdits,
    create: onPasteNewRows,
    onError: onClipboardError,
    setFocus: setFocused,
  })
  const { setSelection: setGridSelection, bounds: selectedRange, filling } = gridRange

  const collapsedGroups = groupHeaders
    ?.filter((group) => group.collapsed)
    .map((group) => group.id)
    .join('|')
  // biome-ignore lint/correctness/useExhaustiveDependencies: a collapsed group changes the visible record indices
  useEffect(() => {
    setFocused(null)
    setEditing(null)
    setGridSelection(null)
  }, [collapsedGroups, setGridSelection])
  const focusCell = useFocusCell({
    rowCount: tableRows.length,
    columnCount: columns.length,
    rowVirtualizer,
    columnVirtualizer,
    pinnedCount,
    layout,
    scrollRef,
    editingRef,
    setFocused,
    setGridSelection,
  })

  const { startEditing, commitEdit } = useCellEditing({
    columns,
    rows,
    users,
    cellRegistry,
    cellErrors,
    a11yLabels,
    onCommitCell,
    onExpandRecord,
    announce,
    focusCell,
    setFocused,
    setEditing,
  })

  const { moveColumn, handleCellKeyDown } = useGridKeyboard({
    columns,
    rows,
    rowHeight,
    editing: editing !== null,
    selectedRowIds,
    scrollRef,
    gridRange,
    a11yLabels,
    announce,
    focusCell,
    startEditing,
    setFocused,
    onCommitCell,
    onCommitCells,
    onExpandRecord,
    onAddRow,
    onShowKeyboardHelp,
    onColumnReorder,
    tabLeaves,
  })

  const toggleRowSelection = useRowSelection(rows, selectedRowIds, onSelectionChange)
  const { draggingCol, startColumnDrag } = useColumnDrag({
    columns,
    widthsRef,
    defaultColumnWidth,
    pinnedWidth,
    scrollRef,
    onColumnReorder,
  })

  const allSelected =
    rows.length > 0 && selectedRowIds !== undefined && rows.every((r) => selectedRowIds.has(r.id))
  const selectedCount = selectedRowIds?.size ?? 0

  const resizeGuideLeft = useMemo(() => {
    if (!resizing) return null
    const vCol = virtualColumns.find((vc) => vc.index === resizing.colIndex)
    if (!vCol) return null
    const scrollOffset = vCol.index < pinnedCount ? (scrollRef.current?.scrollLeft ?? 0) : 0
    return GUTTER_WIDTH + vCol.start + vCol.size + scrollOffset
  }, [pinnedCount, resizing, virtualColumns])

  const searchWord = searchTerm?.trim().toLowerCase()
  const env: GridBodyEnv = {
    columns,
    virtualColumns,
    pinnedCount,
    cellRegistry,
    focused,
    editing,
    selectedRange,
    filling,
    onCommitCells,
    onCommitCell,
    searchWord,
    users,
    cellErrors,
    gridRange,
    setFocused,
    setGridSelection,
    setEditing,
    startEditing,
    commitEdit,
    focusCell,
    handleCellKeyDown,
    labels,
    rowHeight,
    onUploadFiles,
    onCreateSelectOption,
    searchLinkRecords,
    createLinkRecord,
    onExpandRecord,
    onSelectionChange,
    toggleRowSelection,
    tabLeaves,
  }
  return (
    <div
      onKeyDownCapture={(e) => {
        if (onFind && (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'f') {
          e.preventDefault()
          e.stopPropagation()
          onFind()
        }
      }}
      className={`flex h-full min-h-0 flex-col bg-[var(--db-surface)] ${
        resizing ? 'cursor-col-resize select-none' : ''
      }`}
    >
      <div role="status" aria-live="polite" aria-atomic="true" className="sr-only">
        {announcement}
      </div>
      <div
        ref={scrollRef}
        data-grid-scroll
        onScroll={(e) => {
          const { scrollLeft: left, scrollTop: top } = e.currentTarget
          if (summaryColumns) {
            const scroller = e.currentTarget
            scroller.parentElement?.style.setProperty('--db-grid-offset-x', `${left}px`)
          }
          if (!pendingScroll.current) onScrollPositionChange?.({ left, top })
        }}
        onCopy={(event) => gridRange.copy(event, false)}
        onCut={(event) => gridRange.copy(event, true)}
        onPaste={(event) => {
          const target =
            event.target instanceof Element
              ? event.target.closest<HTMLElement>('[data-grid-cell]')
              : null
          const [rowIndex, columnIndex] = target?.dataset.gridCell?.split(':').map(Number) ?? []
          const row = rows[rowIndex ?? focused?.rowIndex ?? -1]
          const column = columns[columnIndex ?? focused?.colIndex ?? -1]
          if (
            onUploadFiles &&
            event.clipboardData.files.length &&
            row &&
            column?.type === 'attachment'
          ) {
            event.preventDefault()
            onUploadFiles(row.id, column.id, Array.from(event.clipboardData.files))
            return
          }
          gridRange.paste(event)
        }}
        className="relative flex-1 overflow-auto overscroll-contain outline-none"
      >
        <div className="relative min-w-full" style={{ width: totalWidth }}>
          <table
            role="grid"
            aria-label={ariaLabel}
            aria-rowcount={(totalCount ?? rows.length) + (groupHeaders?.length ?? 0) + 1}
            aria-colcount={columns.length + 1}
            className="block border-collapse"
            style={{ width: totalWidth }}
          >
            <GridHeader
              allSelected={allSelected}
              rows={rows}
              columns={columns}
              virtualColumns={virtualColumns}
              pinnedCount={pinnedCount}
              resizing={resizing}
              draggingCol={draggingCol}
              totalColumnsWidth={totalColumnsWidth}
              labels={labels}
              scrollRef={scrollRef}
              onSelectionChange={onSelectionChange}
              onHeaderMenu={onHeaderMenu}
              onColumnReorder={onColumnReorder}
              onAddColumn={onAddColumn}
              moveColumn={moveColumn}
              startColumnDrag={startColumnDrag}
              startResize={startResize}
              autoFitColumn={autoFitColumn}
              handleResizeKeyDown={handleResizeKeyDown}
              tabLeaves={tabLeaves}
            />

            <GridBody
              env={env}
              rows={rows}
              layout={layout}
              itemCount={itemCount}
              totalHeight={totalHeight}
              virtualRows={virtualRows}
              selectedRowIds={selectedRowIds}
              emptyMessage={emptyMessage}
              onAddRow={onAddRow}
              onPasteNewRows={onPasteNewRows}
              onToggleGroup={onToggleGroup}
              onAddToGroup={onAddToGroup}
            />
          </table>

          {/* Full-width inline Add record row beneath the table rows */}
          {onAddRow ? (
            <button
              type="button"
              data-grid-add-row="true"
              aria-description={onPasteNewRows ? labels.newRowPasteHint : undefined}
              onClick={onAddRow}
              style={{ height: ADD_ROW_HEIGHT }}
              className="group/add flex w-full items-center border-b border-[var(--db-border)] bg-[var(--db-surface)] text-left text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-accent-soft)] hover:text-[var(--db-accent)] focus-visible:bg-[var(--db-accent-soft)] focus-visible:text-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
            >
              <span
                aria-hidden="true"
                style={{ width: GUTTER_WIDTH }}
                className="sticky left-0 z-10 flex h-full shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] text-base font-semibold text-[var(--db-accent)] transition-colors group-hover/add:bg-[var(--db-accent-soft)]"
              >
                +
              </span>
              <span className="sticky left-[76px] flex items-center gap-2 px-3">
                <span className="font-medium text-[var(--db-text)] group-hover/add:text-[var(--db-accent)]">
                  {labels.addRow}
                </span>
                {addRowShortcut ? (
                  <kbd className="rounded border border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-1.5 py-0.5 font-sans text-[10px] text-[var(--db-text-muted)]">
                    {addRowShortcut}
                  </kbd>
                ) : null}
              </span>
            </button>
          ) : null}

          {/* Full-height resize guide line while dragging */}
          {resizeGuideLeft !== null ? (
            <div
              aria-hidden="true"
              className="pointer-events-none absolute top-0 bottom-0 z-40 w-0.5 bg-[var(--db-accent)]"
              style={{ left: resizeGuideLeft - 1 }}
            />
          ) : null}
        </div>
      </div>

      {summaryColumns && onSummaryChange && columns.length ? (
        <GridSummaryBar
          columns={columns}
          virtualColumns={virtualColumns}
          pinnedCount={pinnedCount}
          labels={labels}
          summaryColumns={summaryColumns}
          onSummaryChange={onSummaryChange}
        />
      ) : null}

      <GridStatusFooter
        rowCount={rows.length}
        totalCount={totalCount}
        totalText={totalText}
        totalTitle={totalTitle}
        recordCountLabel={labels.recordCount}
        selectedCount={selectedCount}
        loadingMore={loadingMore}
        columnCount={columns.length}
        columnCountLabel={labels.fieldCount}
      />
    </div>
  )
}
