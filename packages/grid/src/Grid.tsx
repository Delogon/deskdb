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
import { GridGroupRow } from './GridGroupRow.tsx'
import { FieldTypeIcon } from './icons.tsx'
import { includesCell } from './range.ts'
import { defaultCellRegistry } from './registry.tsx'
import { ScreenReaderTable } from './ScreenReaderTable.tsx'
import {
  type CellPosition,
  defaultGridA11yLabels,
  type GridCellEdit,
  type GridColumn,
  type GridGroupHeader,
  type GridGroupLabels,
  type GridProps,
  type GridRow,
} from './types.ts'
import { useGridRange } from './useGridRange.ts'

const gridFeatures = tableFeatures({
  columnSizingFeature,
})

const GUTTER_WIDTH = 76
const HEADER_HEIGHT = 36
const ADD_COLUMN_WIDTH = 44
const ADD_ROW_HEIGHT = 38
const MIN_COLUMN_WIDTH = 80
const MAX_COLUMN_WIDTH = 800
const AUTO_FIT_MIN_WIDTH = 104
const AUTO_FIT_MAX_WIDTH = 480

const groupLabelsDefault: GridGroupLabels = {
  toggle: (field, value, collapsed) =>
    `${collapsed ? 'Expand' : 'Collapse'} ${field} group ${value}`,
  count: (count, loadedOnly) => `${count} ${loadedOnly ? 'loaded ' : ''}records`,
  add: (field, value) => `Add record to ${field} group ${value}`,
}

type RowItem = { rowIndex: number } | { group: GridGroupHeader }

function colorWash(color: string | undefined): string | undefined {
  return color ? `color-mix(in srgb, ${color} 20%, var(--db-surface))` : undefined
}

function clampWidth(width: number): number {
  return Math.max(MIN_COLUMN_WIDTH, Math.min(MAX_COLUMN_WIDTH, Math.round(width)))
}

function measureTextWidth(text: string, font: string): number {
  if (
    typeof document !== 'undefined' &&
    typeof navigator !== 'undefined' &&
    !/jsdom/i.test(navigator.userAgent)
  ) {
    const canvas = document.createElement('canvas')
    const ctx = canvas.getContext('2d')
    if (ctx) {
      ctx.font = font
      return ctx.measureText(text).width
    }
  }
  return text.length * 7.8
}

function formatValueForMeasure(value: unknown, col: GridColumn): string {
  if (value == null) return ''
  if (typeof value === 'boolean') return ''
  if (typeof value === 'string') {
    const clean = value.charCodeAt(0) === 0 ? value.slice(1) : value
    if (col.type === 'singleSelect') {
      const options = Array.isArray(col.options?.options)
        ? (col.options.options as { id?: string; name?: string }[])
        : []
      const match = options.find((o) => o.id === clean)
      return match?.name ?? clean
    }
    return clean
  }
  if (Array.isArray(value)) {
    return value.map((item) => String(item)).join(', ')
  }
  return String(value)
}

function computeAutoFitWidth(col: GridColumn, rows: readonly GridRow[]): number {
  if (col.type === 'checkbox') return 104
  const headerWidth = measureTextWidth(col.name, '500 12px system-ui, sans-serif') + 52
  let widest = headerWidth
  const sampleLimit = Math.min(rows.length, 200)
  for (let i = 0; i < sampleLimit; i += 1) {
    const row = rows[i]
    if (!row) continue
    const text = formatValueForMeasure(row.values[col.id], col)
    if (!text) continue
    const measured = measureTextWidth(text, '400 13.5px system-ui, sans-serif') + 32
    if (measured > widest) widest = measured
  }
  return Math.max(AUTO_FIT_MIN_WIDTH, Math.min(AUTO_FIT_MAX_WIDTH, Math.ceil(widest)))
}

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
  summaryLabel = 'Column summaries',
  summaryControlLabel = (column) => `Summary for ${column}`,
  onSummaryChange,
  groupHeaders,
  groupLabels = groupLabelsDefault,
  onToggleGroup,
  onAddToGroup,
  frozenColumnCount,
  defaultColumnWidth = 180,
  cellRegistry = defaultCellRegistry,
  users,
  selectedRowIds,
  onSelectionChange,
  onExpandRecord,
  expandRecordLabel = (row) => `Expand record ${row}`,
  onCommitCell,
  onCommitCells,
  onPasteNewRows,
  onUploadFiles,
  onClipboardError,
  newRowPasteHint,
  searchTerm,
  onFind,
  onCreateSelectOption,
  selectEditorLabels,
  searchLinkRecords,
  createLinkRecord,
  linkEditorLabels,
  onAddRow,
  onAddColumn,
  onColumnResize,
  onColumnReorder,
  onHeaderMenu,
  cellErrors,
  retrySaveLabel = 'Retry',
  revertSaveLabel = 'Revert',
  onLoadMore,
  hasMore = false,
  loadingMore = false,
  initialScroll,
  onScrollPositionChange,
  ariaLabel = 'Records grid',
  emptyMessage = 'No records yet.',
  addRowLabel = 'Add record',
  addRowShortcut,
  addColumnLabel = 'Add field',
  recordCountLabel,
  initialRect,
  a11yLabels = defaultGridA11yLabels,
  onShowKeyboardHelp,
}: GridProps) {
  const scrollRef = useRef<HTMLDivElement>(null)
  const pendingScroll = useRef(initialScroll)
  const [viewportWidth, setViewportWidth] = useState(initialRect?.width ?? 0)
  const [focused, setFocused] = useState<CellPosition | null>(null)
  const [editing, setEditing] = useState<{
    rowIndex: number
    colIndex: number
    initialInput?: string
  } | null>(null)
  const editingRef = useRef(editing !== null)
  editingRef.current = editing !== null
  const [widths, setWidths] = useState<Record<string, number>>({})
  const widthsRef = useRef<Record<string, number>>({})
  const [resizing, setResizing] = useState<{
    columnId: string
    colIndex: number
    width: number
  } | null>(null)
  const [draggingCol, setDraggingCol] = useState<{
    fromIndex: number
    toIndex: number
    columnId: string
  } | null>(null)
  const lastSelectedIndex = useRef<number | null>(null)
  const [announcement, setAnnouncement] = useState('')
  // A repeated message is not announced again unless the region changes, so
  // alternate an invisible suffix.
  const announceTick = useRef(false)
  const announce = useCallback((message: string) => {
    announceTick.current = !announceTick.current
    setAnnouncement(announceTick.current ? message : `${message}\u00a0`)
  }, [])

  // Keep widthsRef in sync with local resize state so TanStack Virtual's
  // estimateSize callback always reads the latest width synchronously.
  widthsRef.current = widths

  // Drop local override once the persisted column width catches up.
  useEffect(() => {
    setWidths((prev) => {
      let changed = false
      const next: Record<string, number> = {}
      for (const [id, w] of Object.entries(prev)) {
        const col = columns.find((c) => c.id === id)
        if (!col || col.width === w) {
          changed = true
          continue
        }
        next[id] = w
      }
      return changed ? next : prev
    })
  }, [columns])

  const columnsRef = useRef(columns)
  columnsRef.current = columns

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
  const layout = useMemo(() => {
    if (!groupHeaders?.length) return null
    const items: RowItem[] = []
    const itemByRow: number[] = []
    let groupIndex = 0
    for (let rowIndex = 0; rowIndex <= rows.length; rowIndex += 1) {
      let group = groupHeaders[groupIndex]
      while (group && group.beforeRow <= rowIndex) {
        items.push({ group })
        groupIndex += 1
        group = groupHeaders[groupIndex]
      }
      if (rowIndex < rows.length) {
        itemByRow.push(items.length)
        items.push({ rowIndex })
      }
    }
    return { items, itemByRow }
  }, [groupHeaders, rows.length])
  const itemCount = layout?.items.length ?? tableRows.length

  const getColumnWidth = useCallback(
    (index: number) => {
      const col = columnsRef.current[index]
      if (!col) return defaultColumnWidth
      return widthsRef.current[col.id] ?? col.width ?? defaultColumnWidth
    },
    [defaultColumnWidth],
  )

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

  // Trigger loading the next page when the user scrolls near the bottom.
  const lastVirtualRow = virtualRows.at(-1)
  useEffect(() => {
    if (!lastVirtualRow || !hasMore || loadingMore || !onLoadMore) return
    if (lastVirtualRow.index >= itemCount - 15) {
      onLoadMore()
    }
  }, [lastVirtualRow, hasMore, loadingMore, onLoadMore, itemCount])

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

  const focusCell = useCallback(
    (rowIndex: number, colIndex: number, extendFrom?: CellPosition) => {
      if (tableRows.length === 0 || columns.length === 0) return
      const nextRow = Math.max(0, Math.min(tableRows.length - 1, rowIndex))
      const nextCol = Math.max(0, Math.min(columns.length - 1, colIndex))
      const next = { rowIndex: nextRow, colIndex: nextCol }
      setFocused(next)
      setGridSelection((prev) => ({
        anchor: extendFrom ? (prev?.anchor ?? extendFrom) : next,
        end: next,
      }))
      rowVirtualizer.scrollToIndex(layout?.itemByRow[nextRow] ?? nextRow, { align: 'auto' })
      if (nextCol >= pinnedCount) columnVirtualizer.scrollToIndex(nextCol, { align: 'auto' })
      requestAnimationFrame(() => {
        // An editor that opened in this frame keeps its own focus.
        if (editingRef.current) return
        const el = scrollRef.current?.querySelector<HTMLElement>(
          `[data-grid-cell="${nextRow}:${nextCol}"]`,
        )
        el?.focus({ preventScroll: true })
      })
    },
    [
      tableRows.length,
      columns.length,
      rowVirtualizer,
      columnVirtualizer,
      pinnedCount,
      layout,
      setGridSelection,
    ],
  )

  const moveColumn = useCallback(
    (colIndex: number, delta: -1 | 1) => {
      const target = colIndex + delta
      const col = columns[colIndex]
      if (!onColumnReorder || !col || target < 0 || target >= columns.length) return false
      const ids = columns.map((c) => c.id)
      ids.splice(colIndex, 1)
      ids.splice(target, 0, col.id)
      onColumnReorder(ids)
      announce(a11yLabels.columnMoved(col.name, target + 1, columns.length))
      return true
    },
    [columns, onColumnReorder, announce, a11yLabels],
  )

  const startEditing = useCallback(
    (rowIndex: number, colIndex: number, initialInput?: string) => {
      const col = columns[colIndex]
      const row = rows[rowIndex]
      if (!col || !row) return
      if (col.type === 'attachment' && onExpandRecord) {
        onExpandRecord(row.id)
        return
      }
      if (col.readOnly || !onCommitCell) return
      const plugin = cellRegistry[col.type] ?? cellRegistry.text
      if (!plugin) return
      if (col.type === 'checkbox') {
        const error = cellErrors?.get(`${row.id}:${col.id}`)
        onCommitCell(row.id, col.id, !(error ? error.value : row.values[col.id]))
        return
      }
      if (!plugin.editor) return
      setFocused({ rowIndex, colIndex })
      setEditing({ rowIndex, colIndex, initialInput })
    },
    [columns, rows, cellRegistry, onCommitCell, cellErrors, onExpandRecord],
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
      if (row && col && onCommitCell) {
        const error = cellErrors?.get(`${row.id}:${col.id}`)
        if (error || !Object.is(row.values[col.id] ?? null, value ?? null)) {
          announce(
            a11yLabels.cellUpdated(col.name, rowIndex + 1, formatClipboardCell(value, col, users)),
          )
          onCommitCell(row.id, col.id, value)
        }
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
    [rows, columns, onCommitCell, focusCell, cellErrors, announce, a11yLabels, users],
  )

  const handleCellKeyDown = useCallback(
    (e: React.KeyboardEvent, rowIndex: number, colIndex: number) => {
      if (editing || (e.target instanceof Element && e.target.closest('[data-grid-save-recovery]')))
        return
      const col = columns[colIndex]
      const row = rows[rowIndex]
      if (!col || !row) return

      const current = { rowIndex, colIndex }
      const extend = e.shiftKey ? current : undefined
      if ((e.key === 'F1' || ((e.ctrlKey || e.metaKey) && e.key === '/')) && onShowKeyboardHelp) {
        e.preventDefault()
        onShowKeyboardHelp()
        return
      }
      // Keyboard alternative to dragging a column header (WCAG 2.5.7).
      if (
        e.altKey &&
        e.shiftKey &&
        (e.key === 'ArrowLeft' || e.key === 'ArrowRight') &&
        onColumnReorder
      ) {
        e.preventDefault()
        const delta = e.key === 'ArrowLeft' ? -1 : 1
        if (moveColumn(colIndex, delta)) {
          setFocused({ rowIndex, colIndex: colIndex + delta })
          requestAnimationFrame(() =>
            scrollRef.current
              ?.querySelector<HTMLElement>(`[data-grid-cell="${rowIndex}:${colIndex + delta}"]`)
              ?.focus({ preventScroll: true }),
          )
        }
        return
      }
      // Keyboard alternative to dragging the fill handle (WCAG 2.5.7).
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) {
        const key = e.key.toLowerCase()
        if (key === 'd' || key === 'r') {
          const filled = gridRange.fillSelection(key === 'd' ? 'down' : 'right')
          if (filled) {
            e.preventDefault()
            announce(a11yLabels.filled(filled))
            return
          }
        }
      }
      switch (e.key) {
        case 'ArrowDown':
          e.preventDefault()
          focusCell(rowIndex + 1, colIndex, extend)
          return
        case 'ArrowUp':
          e.preventDefault()
          focusCell(rowIndex - 1, colIndex, extend)
          return
        case 'ArrowRight':
          e.preventDefault()
          focusCell(rowIndex, colIndex + 1, extend)
          return
        case 'ArrowLeft':
          e.preventDefault()
          focusCell(rowIndex, colIndex - 1, extend)
          return
        case 'Tab':
          if (e.shiftKey && (colIndex > 0 || rowIndex > 0)) {
            e.preventDefault()
            if (colIndex > 0) focusCell(rowIndex, colIndex - 1)
            else focusCell(rowIndex - 1, columns.length - 1)
          } else if (!e.shiftKey && (colIndex + 1 < columns.length || rowIndex + 1 < rows.length)) {
            e.preventDefault()
            if (colIndex + 1 < columns.length) focusCell(rowIndex, colIndex + 1)
            else focusCell(rowIndex + 1, 0)
          }
          return
        case 'Home':
          e.preventDefault()
          focusCell(e.metaKey || e.ctrlKey ? 0 : rowIndex, 0, extend)
          return
        case 'End':
          e.preventDefault()
          focusCell(e.metaKey || e.ctrlKey ? rows.length - 1 : rowIndex, columns.length - 1, extend)
          return
        case 'PageDown':
        case 'PageUp': {
          e.preventDefault()
          const page = Math.max(
            1,
            Math.floor((scrollRef.current?.clientHeight || 15 * rowHeight) / rowHeight),
          )
          focusCell(rowIndex + (e.key === 'PageDown' ? page : -page), colIndex, extend)
          return
        }
        case 'Enter':
          if (e.shiftKey && onAddRow) {
            e.preventDefault()
            onAddRow()
            return
          }
          e.preventDefault()
          startEditing(rowIndex, colIndex)
          return
        case 'F2':
          e.preventDefault()
          startEditing(rowIndex, colIndex)
          return
        case ' ':
          if (onExpandRecord && selectedRowIds?.has(row.id)) {
            e.preventDefault()
            onExpandRecord(row.id)
          } else if (col.type === 'checkbox') {
            e.preventDefault()
            startEditing(rowIndex, colIndex)
          }
          return
        case 'Escape':
          setGridSelection({ anchor: current, end: current })
          return
        case 'Delete':
        case 'Backspace':
          if (!onCommitCell && !onCommitCells) return
          e.preventDefault()
          gridRange.clear(gridRange.getRange(current))
          return
        default:
          if (
            col.type === 'rating' &&
            !col.readOnly &&
            !e.ctrlKey &&
            !e.metaKey &&
            !e.altKey &&
            /^[0-9]$/.test(e.key)
          ) {
            e.preventDefault()
            const max = typeof col.options?.max === 'number' ? col.options.max : 5
            const digit = Number(e.key)
            if (digit === 0) {
              onCommitCell?.(row.id, col.id, null)
            } else if (digit <= max) {
              onCommitCell?.(row.id, col.id, digit)
            }
            return
          }
          // Typing a single printable character opens the editor with that character.
          if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
            if (col.type !== 'checkbox' && col.type !== 'rating' && !col.readOnly) {
              e.preventDefault()
              startEditing(rowIndex, colIndex, e.key)
            }
          }
      }
    },
    [
      editing,
      columns,
      rows,
      focusCell,
      startEditing,
      onCommitCell,
      onCommitCells,
      onExpandRecord,
      selectedRowIds,
      onAddRow,
      gridRange,
      rowHeight,
      setGridSelection,
      onShowKeyboardHelp,
      onColumnReorder,
      moveColumn,
      announce,
      a11yLabels,
    ],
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

  const applyColumnWidth = useCallback(
    (colId: string, nextWidth: number, persist: boolean) => {
      const clamped = clampWidth(nextWidth)
      widthsRef.current = { ...widthsRef.current, [colId]: clamped }
      setWidths((prev) => ({ ...prev, [colId]: clamped }))
      columnVirtualizer.measure()
      if (persist) {
        onColumnResize?.(colId, clamped)
      }
      return clamped
    },
    [columnVirtualizer, onColumnResize],
  )

  const autoFitColumn = useCallback(
    (col: GridColumn) => {
      const fitted = computeAutoFitWidth(col, rows)
      applyColumnWidth(col.id, fitted, true)
    },
    [rows, applyColumnWidth],
  )

  const startResize = useCallback(
    (
      e: React.PointerEvent<HTMLButtonElement>,
      col: GridColumn,
      colIndex: number,
      initialWidth: number,
    ) => {
      if (e.button !== 0) return
      e.preventDefault()
      e.stopPropagation()

      const handle = e.currentTarget
      const pointerId = e.pointerId
      try {
        handle.setPointerCapture?.(pointerId)
      } catch {
        // Ignore in synthetic environments without active pointer.
      }

      const startX = e.clientX
      let latest = initialWidth
      setResizing({ columnId: col.id, colIndex, width: initialWidth })

      const onMove = (moveEvent: PointerEvent) => {
        latest = clampWidth(initialWidth + moveEvent.clientX - startX)
        widthsRef.current = { ...widthsRef.current, [col.id]: latest }
        setWidths((prev) => ({ ...prev, [col.id]: latest }))
        setResizing({ columnId: col.id, colIndex, width: latest })
        columnVirtualizer.measure()
      }

      const finish = (commit: boolean) => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onCancel)
        try {
          if (handle.hasPointerCapture?.(pointerId)) {
            handle.releasePointerCapture(pointerId)
          }
        } catch {
          // Ignore if capture was already released.
        }
        setResizing(null)
        columnVirtualizer.measure()
        if (commit && latest !== initialWidth) {
          onColumnResize?.(col.id, latest)
        }
      }

      const onUp = () => finish(true)
      const onCancel = () => {
        widthsRef.current = { ...widthsRef.current, [col.id]: initialWidth }
        setWidths((prev) => ({ ...prev, [col.id]: initialWidth }))
        finish(false)
      }

      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onCancel)
    },
    [onColumnResize, columnVirtualizer],
  )

  const startColumnDrag = useCallback(
    (e: React.PointerEvent<HTMLElement>, col: GridColumn, colIndex: number) => {
      if (!onColumnReorder || e.button !== 0) return
      const target = e.target as HTMLElement | null
      if (target?.closest('button, input, select, a')) return

      const startX = e.clientX
      let active = false
      let latestTarget = colIndex

      const resolveDropIndex = (clientX: number): number => {
        const scroller = scrollRef.current
        if (!scroller) return colIndex
        const rect = scroller.getBoundingClientRect()
        const offset = clientX - rect.left - GUTTER_WIDTH
        const x = offset < pinnedWidth ? offset : offset + scroller.scrollLeft
        let acc = 0
        for (let i = 0; i < columns.length; i += 1) {
          const c = columns[i]
          if (!c) continue
          const w = widthsRef.current[c.id] ?? c.width ?? defaultColumnWidth
          if (x < acc + w / 2) {
            return i > colIndex ? i - 1 : i
          }
          acc += w
        }
        return columns.length - 1
      }

      const onMove = (moveEvent: PointerEvent) => {
        if (!active && Math.abs(moveEvent.clientX - startX) < 6) return
        active = true
        latestTarget = resolveDropIndex(moveEvent.clientX)
        setDraggingCol({ fromIndex: colIndex, toIndex: latestTarget, columnId: col.id })
      }

      const cleanup = () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onCancel)
        setDraggingCol(null)
      }

      const onUp = () => {
        const shouldReorder = active && latestTarget !== colIndex
        cleanup()
        if (!shouldReorder) return
        const ids = columns.map((c) => c.id)
        const [moved] = ids.splice(colIndex, 1)
        if (!moved) return
        ids.splice(latestTarget, 0, moved)
        onColumnReorder(ids)
      }

      const onCancel = () => cleanup()

      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onCancel)
    },
    [columns, defaultColumnWidth, onColumnReorder, pinnedWidth],
  )

  const handleResizeKeyDown = useCallback(
    (e: React.KeyboardEvent, col: GridColumn, currentWidth: number) => {
      const step = e.shiftKey ? 48 : 16
      if (e.key === 'ArrowRight') {
        e.preventDefault()
        e.stopPropagation()
        applyColumnWidth(col.id, currentWidth + step, true)
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault()
        e.stopPropagation()
        applyColumnWidth(col.id, currentWidth - step, true)
      } else if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault()
        e.stopPropagation()
        autoFitColumn(col)
      }
    },
    [applyColumnWidth, autoFitColumn],
  )

  const totalColumnsWidth = columnVirtualizer.getTotalSize()
  const totalWidth = GUTTER_WIDTH + totalColumnsWidth + (onAddColumn ? ADD_COLUMN_WIDTH : 0)
  const totalHeight = rowVirtualizer.getTotalSize()

  useLayoutEffect(() => {
    const target = pendingScroll.current
    const scroller = scrollRef.current
    if (!target || !scroller) return
    scroller.scrollTo(target.left, Math.min(target.top, totalHeight))
    if (scroller.scrollTop >= target.top - 1 || !hasMore) {
      pendingScroll.current = undefined
    } else if (!loadingMore) {
      onLoadMore?.()
    }
  }, [totalHeight, hasMore, loadingMore, onLoadMore])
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
            {/* Sticky Header */}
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
                            if (
                              e.shiftKey &&
                              moveColumn(vCol.index, e.key === 'ArrowLeft' ? -1 : 1)
                            ) {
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
                      aria-label={addColumnLabel}
                      title={addColumnLabel}
                      className="flex h-full w-full items-center justify-center text-base font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-accent)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
                    >
                      <span aria-hidden="true">+</span>
                    </button>
                  </th>
                ) : null}
              </tr>
            </thead>

            {/* Virtualized Body */}
            <tbody
              role="rowgroup"
              className="relative block"
              style={{ height: itemCount === 0 ? 'auto' : totalHeight }}
            >
              {itemCount === 0 ? (
                <tr role="row" className="block border-b border-[var(--db-border-subtle)]">
                  <td
                    role="gridcell"
                    className="flex flex-col items-start gap-3 px-6 py-10 text-sm text-[var(--db-text-muted)]"
                  >
                    <p>{emptyMessage}</p>
                    {onAddRow ? (
                      <button
                        type="button"
                        data-grid-empty-add-row
                        aria-description={onPasteNewRows ? newRowPasteHint : undefined}
                        onClick={onAddRow}
                        className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3.5 py-2 text-xs font-medium text-[var(--db-accent-text)] shadow-xs transition hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                      >
                        <span aria-hidden="true" className="text-sm leading-none">
                          +
                        </span>
                        {addRowLabel}
                      </button>
                    ) : null}
                  </td>
                </tr>
              ) : (
                virtualRows.map((vRow) => {
                  const item = layout?.items[vRow.index]
                  if (item && 'group' in item) {
                    return (
                      <tr
                        key={item.group.id}
                        role="row"
                        aria-rowindex={vRow.index + 2}
                        data-grid-group
                        className="absolute left-0 block w-full border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
                        style={{ top: vRow.start, height: vRow.size }}
                      >
                        <GridGroupRow
                          group={item.group}
                          columns={columns}
                          virtualColumns={virtualColumns}
                          gutterWidth={GUTTER_WIDTH}
                          pinnedCount={pinnedCount}
                          labels={groupLabels}
                          onToggle={onToggleGroup}
                          onAdd={onAddToGroup}
                        />
                      </tr>
                    )
                  }
                  const rowIndex = item?.rowIndex ?? vRow.index
                  const tableRow = tableRows[rowIndex]
                  const row = tableRow?.original
                  if (!row) return null
                  const isSelected = selectedRowIds?.has(row.id) ?? false
                  const isRowEditing = editing?.rowIndex === rowIndex
                  return (
                    <tr
                      key={row.id}
                      role="row"
                      aria-rowindex={vRow.index + 2}
                      aria-selected={isSelected || undefined}
                      data-grid-row-color={row.rowColor}
                      className={`group/row absolute left-0 flex w-full border-b border-[var(--db-border-subtle)] transition-colors ${
                        isRowEditing ? 'z-20' : ''
                      } ${
                        isSelected
                          ? 'bg-[var(--db-accent-soft)]'
                          : 'bg-[var(--db-surface)] hover:bg-[var(--db-surface-hover)]'
                      }`}
                      style={{
                        top: vRow.start,
                        height: vRow.size,
                        backgroundColor: isSelected ? undefined : colorWash(row.rowColor),
                      }}
                    >
                      {/* Sticky row number / selection gutter */}
                      <td
                        role="gridcell"
                        data-grid-row-index={rowIndex}
                        aria-colindex={1}
                        className={`sticky left-0 z-30 flex shrink-0 items-center justify-center border-r border-[var(--db-border)] p-0 text-xs tabular-nums text-[var(--db-text-muted)] ${
                          isSelected
                            ? 'bg-[var(--db-accent-soft)]'
                            : 'bg-[var(--db-surface-subtle)] group-hover/row:bg-[var(--db-surface-hover)]'
                        }`}
                        style={{ width: GUTTER_WIDTH }}
                      >
                        {onSelectionChange ? (
                          <label className="flex h-full min-w-0 flex-1 cursor-pointer items-center justify-center gap-1 px-0.5">
                            <input
                              type="checkbox"
                              checked={isSelected}
                              aria-label={`Select row ${rowIndex + 1}`}
                              onKeyDown={(event) => {
                                if (event.key === ' ' && isSelected && onExpandRecord) {
                                  event.preventDefault()
                                  onExpandRecord(row.id)
                                }
                              }}
                              onChange={(e) =>
                                toggleRowSelection(rowIndex, (e.nativeEvent as MouseEvent).shiftKey)
                              }
                              className={`size-6 cursor-pointer rounded accent-[var(--db-accent)] focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] ${
                                isSelected
                                  ? 'opacity-100'
                                  : 'opacity-45 group-hover/row:opacity-100'
                              }`}
                            />
                            <span className="truncate text-right text-[11px] text-[var(--db-text-muted)]">
                              {rowIndex + 1}
                            </span>
                          </label>
                        ) : (
                          <span>{rowIndex + 1}</span>
                        )}
                        {onExpandRecord ? (
                          <button
                            type="button"
                            onClick={() => onExpandRecord(row.id)}
                            aria-label={expandRecordLabel(rowIndex + 1)}
                            title={expandRecordLabel(rowIndex + 1)}
                            className="mr-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded text-sm opacity-0 group-hover/row:opacity-100 hover:bg-[var(--db-accent-soft)] hover:text-[var(--db-accent)] focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] pointer-coarse:opacity-100"
                          >
                            <span aria-hidden="true">↗</span>
                          </button>
                        ) : null}
                      </td>

                      {/* Virtualized cells */}
                      {virtualColumns.map((vCol) => {
                        const col = columns[vCol.index]
                        if (!col) return null
                        const pinned = vCol.index < pinnedCount
                        const plugin = cellRegistry[col.type] ?? cellRegistry.text
                        const isFocused =
                          focused?.rowIndex === rowIndex && focused?.colIndex === vCol.index
                        const isEditing =
                          editing?.rowIndex === rowIndex && editing?.colIndex === vCol.index
                        const isTabStop =
                          isFocused || (focused === null && rowIndex === 0 && vCol.index === 0)
                        const inRange = Boolean(
                          selectedRange && includesCell(selectedRange, rowIndex, vCol.index),
                        )
                        const inFill = Boolean(
                          filling && includesCell(filling, rowIndex, vCol.index),
                        )
                        const showFillHandle =
                          (onCommitCells || onCommitCell) &&
                          !editing &&
                          selectedRange &&
                          rowIndex === selectedRange.bottom &&
                          vCol.index === selectedRange.right
                        const searchMatch = Boolean(
                          searchWord &&
                            formatClipboardCell(row.values[col.id], col, users)
                              .toLowerCase()
                              .includes(searchWord),
                        )
                        const cellError = cellErrors?.get(`${row.id}:${col.id}`)
                        const cellValue = cellError ? cellError.value : row.values[col.id]
                        const evaluationError = row.evaluationErrors?.[col.id]
                        const recoveryId = cellError ? `save-${row.id}-${col.id}` : undefined
                        const color = row.cellColors?.[col.id]
                        const backgroundColor =
                          isEditing || isSelected || inRange || cellError
                            ? undefined
                            : colorWash(color ?? (pinned ? row.rowColor : undefined))

                        return (
                          <td
                            key={col.id}
                            role="gridcell"
                            aria-colindex={vCol.index + 2}
                            aria-readonly={col.readOnly || undefined}
                            aria-invalid={cellError || evaluationError ? true : undefined}
                            aria-describedby={recoveryId}
                            data-readonly={col.readOnly || undefined}
                            data-grid-pinned={pinned || undefined}
                            data-focused={isFocused || undefined}
                            data-grid-range={inRange || undefined}
                            data-grid-fill-preview={inFill || undefined}
                            data-grid-search-match={searchMatch || undefined}
                            data-grid-cell-color={color}
                            data-editing={isEditing || undefined}
                            data-error={cellError ? 'true' : undefined}
                            tabIndex={isTabStop ? 0 : -1}
                            data-grid-cell={`${rowIndex}:${vCol.index}`}
                            onPointerDown={(event) => {
                              if (
                                event.target instanceof Element &&
                                event.target.closest('[data-grid-save-recovery]')
                              )
                                return
                              gridRange.selectByPointer(event, {
                                rowIndex: rowIndex,
                                colIndex: vCol.index,
                              })
                            }}
                            onClick={(event) => {
                              if (isEditing || event.detail !== 0) return
                              const cell = { rowIndex: rowIndex, colIndex: vCol.index }
                              setFocused(cell)
                              setGridSelection({ anchor: cell, end: cell })
                            }}
                            onDoubleClick={(event) => {
                              if (
                                event.target instanceof Element &&
                                event.target.closest('[data-grid-save-recovery]')
                              )
                                return
                              startEditing(rowIndex, vCol.index)
                            }}
                            onDragOver={
                              col.type === 'attachment' && onUploadFiles
                                ? (event) => {
                                    if (event.dataTransfer.types.includes('Files'))
                                      event.preventDefault()
                                  }
                                : undefined
                            }
                            onDrop={
                              col.type === 'attachment' && onUploadFiles
                                ? (event) => {
                                    if (!event.dataTransfer.files.length) return
                                    event.preventDefault()
                                    onUploadFiles(
                                      row.id,
                                      col.id,
                                      Array.from(event.dataTransfer.files),
                                    )
                                  }
                                : undefined
                            }
                            onKeyDown={(e) => handleCellKeyDown(e, rowIndex, vCol.index)}
                            style={{
                              left: GUTTER_WIDTH + vCol.start,
                              width: vCol.size,
                              backgroundColor,
                            }}
                            className={`db-grid-cell group/cell flex h-full items-center border-r border-[var(--db-border-subtle)] p-0 outline-none ${pinned ? `sticky shrink-0 ${isEditing || cellError ? 'z-40' : 'z-30'} ${isSelected ? 'bg-[var(--db-accent-soft)]' : 'bg-[var(--db-surface)] group-hover/row:bg-[var(--db-surface-hover)]'}` : 'absolute top-0'} ${
                              isEditing
                                ? `${pinned ? '' : 'z-30'} bg-[var(--db-surface)] shadow-xs ring-2 ring-inset ring-[var(--db-accent)]`
                                : cellError
                                  ? `${pinned ? '' : 'z-20 bg-[var(--db-danger-soft)]/40'} ring-2 ring-inset ring-[var(--db-danger)]`
                                  : isFocused
                                    ? `${pinned ? '' : 'z-10'} ring-2 ring-inset ring-[var(--db-accent)]`
                                    : ''
                            } ${searchMatch && !isEditing ? 'ring-2 ring-inset ring-[var(--db-warning)]' : ''} ${inFill ? 'outline-dashed outline-1 -outline-offset-1 outline-[var(--db-accent)]' : ''} ${inRange && !isEditing && !isFocused ? 'bg-[var(--db-accent-soft)]' : ''} ${plugin?.align === 'center' ? 'justify-center' : ''}`}
                          >
                            {cellError && !isEditing ? (
                              <div
                                data-grid-save-recovery
                                className="invisible absolute top-full left-0 z-50 w-max max-w-64 rounded-md border border-[var(--db-danger)]/40 bg-[var(--db-surface-elevated)] px-2.5 py-2 text-xs text-[var(--db-danger)] shadow-md group-focus-within/cell:visible group-hover/cell:visible"
                              >
                                <span id={recoveryId}>{cellError.message}</span>
                                <div className="mt-1.5 flex items-center gap-2">
                                  <button
                                    type="button"
                                    className="rounded border border-[var(--db-danger)]/40 px-1.5 py-0.5 font-medium focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
                                    onClick={cellError.retry}
                                  >
                                    {retrySaveLabel}
                                  </button>
                                  <button
                                    type="button"
                                    className="underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
                                    onClick={cellError.revert}
                                  >
                                    {revertSaveLabel}
                                  </button>
                                </div>
                              </div>
                            ) : null}
                            {isEditing && plugin?.editor ? (
                              plugin.editor({
                                value: cellValue,
                                initialInput: editing.initialInput,
                                column: col,
                                row,
                                users,
                                onCreateSelectOption,
                                selectEditorLabels,
                                searchLinkRecords,
                                createLinkRecord,
                                linkEditorLabels,
                                commit: (val, move) => commitEdit(rowIndex, vCol.index, val, move),
                                cancel: () => {
                                  setEditing(null)
                                  focusCell(rowIndex, vCol.index)
                                },
                              })
                            ) : (
                              <div className="flex h-full w-full items-center overflow-hidden px-2.5">
                                {evaluationError ? (
                                  <span
                                    className="truncate text-[var(--db-danger)]"
                                    title={evaluationError.message}
                                  >
                                    {evaluationError.message}
                                  </span>
                                ) : (
                                  plugin?.render({
                                    value: cellValue,
                                    column: col,
                                    row,
                                    focused: isFocused,
                                    editing: isEditing,
                                    wrapText: rowHeight > 36,
                                    users,
                                    commit: (val) => onCommitCell?.(row.id, col.id, val),
                                    openRecord: onExpandRecord
                                      ? () => onExpandRecord(row.id)
                                      : undefined,
                                  })
                                )}
                              </div>
                            )}
                            {showFillHandle ? (
                              <span
                                aria-hidden="true"
                                data-grid-fill-handle
                                onPointerDown={gridRange.startFill}
                                className="absolute right-0 bottom-0 z-10 h-3 w-3 cursor-crosshair touch-none bg-[var(--db-accent)] ring-1 ring-[var(--db-surface)]"
                              />
                            ) : null}
                          </td>
                        )
                      })}
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>

          {/* Full-width inline Add record row beneath the table rows */}
          {onAddRow ? (
            <button
              type="button"
              data-grid-add-row="true"
              aria-description={onPasteNewRows ? newRowPasteHint : undefined}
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
                  {addRowLabel}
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
        <section
          aria-label={summaryLabel}
          className="relative h-9 shrink-0 overflow-hidden border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
        >
          <span
            className="absolute inset-y-0 left-0 z-30 flex items-center justify-center bg-[var(--db-surface-subtle)] text-xs font-semibold text-[var(--db-text-muted)]"
            style={{ width: GUTTER_WIDTH }}
            title={summaryLabel}
            aria-hidden="true"
          >
            Σ
          </span>
          {virtualColumns.map((vCol) => {
            const col = columns[vCol.index]
            const spec = col && summaryColumns[col.id]
            if (!col || !spec) return null
            const pinned = vCol.index < pinnedCount
            const offset = GUTTER_WIDTH + vCol.start
            return (
              <div
                key={col.id}
                data-grid-summary={col.id}
                className={`absolute inset-y-0 flex items-center justify-between gap-1 border-r border-[var(--db-border-subtle)] bg-[var(--db-surface-subtle)] px-1.5 text-xs ${pinned ? 'z-20' : ''}`}
                style={{
                  left: pinned ? offset : `calc(${offset}px - var(--db-grid-offset-x, 0px))`,
                  width: vCol.size,
                }}
              >
                <select
                  aria-label={summaryControlLabel(col.name)}
                  className="min-w-0 max-w-[55%] rounded p-0.5 text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                  value={spec.operator ?? ''}
                  onChange={(event) => onSummaryChange(col.id, event.target.value)}
                >
                  <option value="">—</option>
                  {spec.options.map((item) => (
                    <option key={item.operator} value={item.operator}>
                      {item.label}
                    </option>
                  ))}
                </select>
                <span
                  className="min-w-0 truncate font-medium tabular-nums text-[var(--db-text)]"
                  title={spec.value}
                >
                  {spec.value}
                </span>
              </div>
            )
          })}
        </section>
      ) : null}

      {/* Status Footer */}
      <div className="flex h-8 shrink-0 items-center justify-between border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 text-xs text-[var(--db-text-muted)]">
        <div className="flex items-center gap-3 tabular-nums">
          <span title={totalTitle}>
            {totalCount !== undefined
              ? `${rows.length.toLocaleString()} / ${totalText ?? totalCount.toLocaleString()}`
              : rows.length.toLocaleString()}
            {recordCountLabel ? ` ${recordCountLabel}` : ''}
          </span>
          {selectedCount > 0 ? (
            <span className="rounded-full bg-[var(--db-accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--db-accent)]">
              {selectedCount.toLocaleString()} selected
            </span>
          ) : null}
          {loadingMore ? <span>· …</span> : null}
        </div>
        <div className="hidden text-[11px] text-[var(--db-text-muted)] sm:block">
          {columns.length} {columns.length === 1 ? 'field' : 'fields'}
        </div>
      </div>
    </div>
  )
}
