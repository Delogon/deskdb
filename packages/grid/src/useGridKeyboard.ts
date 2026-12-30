import { useCallback } from 'react'
import type { CellPosition, GridColumn, GridLabels, GridRow } from './types.ts'
import type { useGridRange } from './useGridRange.ts'

interface GridKeyboardOptions {
  columns: readonly GridColumn[]
  rows: readonly GridRow[]
  rowHeight: number
  editing: boolean
  selectedRowIds?: ReadonlySet<string>
  scrollRef: { readonly current: HTMLElement | null }
  gridRange: ReturnType<typeof useGridRange>
  a11yLabels: GridLabels['a11y']
  announce: (message: string) => void
  focusCell: (rowIndex: number, colIndex: number, extendFrom?: CellPosition) => void
  startEditing: (rowIndex: number, colIndex: number, initialInput?: string) => void
  setFocused: (cell: CellPosition | null) => void
  onCommitCell?: (rowId: string, columnId: string, value: unknown) => void
  onCommitCells?: unknown
  onExpandRecord?: (rowId: string) => void
  onAddRow?: () => void
  onShowKeyboardHelp?: () => void
  onColumnReorder?: (columnIds: string[]) => void
  tabLeaves?: boolean
}

/** Arrow, tab, page and editing keys of a focused cell, and the keyboard column move. */
export function useGridKeyboard({
  columns,
  rows,
  rowHeight,
  editing,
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
}: GridKeyboardOptions) {
  const { setSelection: setGridSelection } = gridRange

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
          // Left to the browser: nothing else in such a grid is a tab stop.
          if (tabLeaves) return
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
        case ' ': {
          // With the expand button out of the tab order, Space is its key.
          const ticks = col.type === 'checkbox' && !col.readOnly && Boolean(onCommitCell)
          if (onExpandRecord && (selectedRowIds?.has(row.id) || (tabLeaves && !ticks))) {
            e.preventDefault()
            onExpandRecord(row.id)
          } else if (col.type === 'checkbox') {
            e.preventDefault()
            startEditing(rowIndex, colIndex)
          }
          return
        }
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
      scrollRef,
      setFocused,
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
      tabLeaves,
    ],
  )

  return { moveColumn, handleCellKeyDown }
}
