import {
  type ClipboardEvent,
  type PointerEvent,
  type RefObject,
  useEffect,
  useRef,
  useState,
} from 'react'
import {
  formatClipboardCell,
  isOwnCopy,
  parseClipboardCell,
  pasteReadings,
  readGridClipboard,
  writeGridClipboard,
} from './clipboard.ts'
import {
  type CellRange,
  type CellSelection,
  fillArea,
  fillEdits,
  positionOf,
  positions,
  selectionRange,
} from './range.ts'
import type {
  CellPosition,
  CellRegistry,
  GridCellEdit,
  GridClipboardError,
  GridColumn,
  GridRow,
  GridUser,
} from './types.ts'

interface GridRangeOptions {
  columns: readonly GridColumn[]
  rows: readonly GridRow[]
  users?: readonly GridUser[]
  cellRegistry: CellRegistry
  scroller: RefObject<HTMLDivElement | null>
  canEdit: boolean
  editing: boolean
  commit: (edits: GridCellEdit[]) => void
  create?: (rows: Record<string, unknown>[]) => void
  onError?: (error: GridClipboardError) => void
  setFocus: (cell: CellPosition) => void
}

export function useGridRange({
  columns,
  rows,
  users,
  cellRegistry,
  scroller,
  canEdit,
  editing,
  commit,
  create,
  onError,
  setFocus,
}: GridRangeOptions) {
  const [selection, setSelection] = useState<CellSelection | null>(null)
  const [fillTarget, setFillTarget] = useState<CellPosition | null>(null)
  const bounds = selection ? selectionRange(selection) : null
  const filling = bounds && fillTarget ? fillArea(bounds, fillTarget) : null
  const detach = useRef<(() => void) | null>(null)

  useEffect(() => () => detach.current?.(), [])

  const getRange = (cell: CellPosition) =>
    bounds &&
    cell.rowIndex >= bounds.top &&
    cell.rowIndex <= bounds.bottom &&
    cell.colIndex >= bounds.left &&
    cell.colIndex <= bounds.right
      ? bounds
      : selectionRange({ anchor: cell, end: cell })

  const clear = (range: CellRange) => {
    const edits: GridCellEdit[] = []
    for (const { rowIndex, colIndex } of positions(range)) {
      const row = rows[rowIndex]
      const column = columns[colIndex]
      if (!row || !column || column.readOnly) continue
      edits.push({
        rowId: row.id,
        columnId: column.id,
        value: cellRegistry[column.type]?.emptyValue ?? null,
      })
    }
    commit(edits)
  }

  const trackCells = (
    pointerId: number,
    onMove: (cell: CellPosition) => void,
    onFinish: (cell: CellPosition | null) => void,
  ) => {
    detach.current?.()
    let last: CellPosition | null = null
    const selectAtPointer = (event: globalThis.PointerEvent) => {
      if (event.pointerId !== pointerId) return
      const el = document.elementFromPoint(event.clientX, event.clientY)
      if (!el || !scroller.current?.contains(el)) return
      const position = positionOf(el)
      if (
        !position ||
        (position.rowIndex === last?.rowIndex && position.colIndex === last.colIndex)
      )
        return
      last = position
      onMove(position)
    }
    const finish = (event: globalThis.PointerEvent) => {
      if (event.pointerId !== pointerId) return
      selectAtPointer(event)
      cleanup()
      onFinish(last)
    }
    const cancel = (event: globalThis.PointerEvent) => {
      if (event.pointerId !== pointerId) return
      cleanup()
      onFinish(null)
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', selectAtPointer)
      window.removeEventListener('pointerup', finish)
      window.removeEventListener('pointercancel', cancel)
      detach.current = null
    }
    detach.current = cleanup
    window.addEventListener('pointermove', selectAtPointer)
    window.addEventListener('pointerup', finish)
    window.addEventListener('pointercancel', cancel)
  }

  const selectByPointer = (event: PointerEvent<HTMLTableCellElement>, cell: CellPosition) => {
    if (
      editing ||
      event.button !== 0 ||
      (event.target instanceof Element &&
        event.target.closest('input, button, a, textarea, select, [data-grid-fill-handle]'))
    )
      return
    const anchor = event.shiftKey ? (selection?.anchor ?? cell) : cell
    setFocus(cell)
    setSelection({ anchor, end: cell })
    if (event.pointerType === 'touch') return

    event.preventDefault()
    event.currentTarget.focus({ preventScroll: true })
    trackCells(
      event.pointerId,
      (to) => setSelection({ anchor, end: to }),
      () => {},
    )
  }

  /**
   * Keyboard and single-pointer alternative to dragging the fill handle:
   * repeats the first row (down) or first column (right) of the selection over
   * the rest of it.
   */
  const fillSelection = (direction: 'down' | 'right') => {
    if (!bounds || !canEdit) return false
    const down = direction === 'down'
    if (down ? bounds.top === bounds.bottom : bounds.left === bounds.right) return false
    const source = down ? { ...bounds, bottom: bounds.top } : { ...bounds, right: bounds.left }
    const area = down ? { ...bounds, top: bounds.top + 1 } : { ...bounds, left: bounds.left + 1 }
    try {
      const edits = fillEdits(source, area, columns, rows, users)
      commit(edits)
      return edits.length
    } catch (error) {
      onError?.({ kind: 'invalid', column: error instanceof Error ? error.message : '' })
      return false
    }
  }

  const startFill = (event: PointerEvent) => {
    if (!bounds || !canEdit || event.button !== 0) return
    event.preventDefault()
    event.stopPropagation()
    const source = bounds
    trackCells(event.pointerId, setFillTarget, (target) => {
      setFillTarget(null)
      if (!target) return
      const area = fillArea(source, target)
      if (!area) return
      try {
        commit(fillEdits(source, area, columns, rows, users))
        setSelection({
          anchor: {
            rowIndex: Math.min(source.top, area.top),
            colIndex: Math.min(source.left, area.left),
          },
          end: {
            rowIndex: Math.max(source.bottom, area.bottom),
            colIndex: Math.max(source.right, area.right),
          },
        })
      } catch (error) {
        onError?.({ kind: 'invalid', column: error instanceof Error ? error.message : '' })
      }
    })
  }

  const copy = (event: ClipboardEvent, cut: boolean) => {
    if (editing || !(event.target instanceof Element)) return
    const pos = positionOf(event.target)
    const rowGutter =
      event.target.closest<HTMLElement>('[data-grid-row-index]')?.dataset.gridRowIndex
    if ((!pos && rowGutter === undefined) || (cut && !canEdit)) return
    const range = pos
      ? getRange(pos)
      : { top: Number(rowGutter), bottom: Number(rowGutter), left: 0, right: columns.length - 1 }
    const matrix = rows
      .slice(range.top, range.bottom + 1)
      .map((row) =>
        columns
          .slice(range.left, range.right + 1)
          .map((col) => formatClipboardCell(row.values[col.id], col, users)),
      )
    if (!matrix.length) return
    event.preventDefault()
    writeGridClipboard(event.clipboardData, matrix)
    if (cut) clear(range)
  }

  const paste = (event: ClipboardEvent) => {
    if (editing || !(event.target instanceof Element)) return
    const newRow = Boolean(event.target.closest('[data-grid-add-row], [data-grid-empty-add-row]'))
    const gutter = event.target.closest<HTMLElement>('[data-grid-row-index]')?.dataset.gridRowIndex
    const pos =
      positionOf(event.target) ??
      (gutter === undefined ? null : { rowIndex: Number(gutter), colIndex: 0 })
    if (newRow ? !create : !pos || !canEdit) return
    const matrix = readGridClipboard(event.clipboardData)
    if (!matrix) return
    event.preventDefault()

    const range = pos && !newRow ? getRange(pos) : { top: 0, left: 0, right: 0, bottom: 0 }
    const repeatCell = !newRow && matrix.length === 1 && matrix[0]?.length === 1
    const lineCount = repeatCell ? range.bottom - range.top + 1 : matrix.length
    const widest = repeatCell
      ? range.right - range.left + 1
      : matrix.reduce((max, line) => Math.max(max, line.length), 0)

    if ((!newRow && lineCount + range.top > rows.length) || widest + range.left > columns.length) {
      onError?.({ kind: 'doesNotFit' })
      return
    }

    const readings = pasteReadings(
      matrix,
      Array.from({ length: widest }, (_, j) => columns[range.left + j]),
      isOwnCopy(
        event.clipboardData.getData('text/plain'),
        event.clipboardData.getData('text/html'),
      ),
    )
    const edits: GridCellEdit[] = []
    const additions: Record<string, unknown>[] = []
    try {
      for (let i = 0; i < lineCount; i += 1) {
        const line = repeatCell ? matrix[0] : matrix[i]
        if (!line) continue
        const data: Record<string, unknown> = {}
        const row = rows[range.top + i]
        const width = repeatCell ? widest : line.length
        for (let j = 0; j < width; j += 1) {
          const column = columns[range.left + j]
          if (!column || column.readOnly) continue
          const text = line[repeatCell ? 0 : j] ?? ''
          const value = parseClipboardCell(text, column, users, readings[repeatCell ? 0 : j])
          if (newRow) {
            if (value != null) data[column.id] = value
          } else if (row) {
            edits.push({ rowId: row.id, columnId: column.id, value })
          }
        }
        if (newRow) additions.push(data)
      }
    } catch (error) {
      onError?.({ kind: 'invalid', column: error instanceof Error ? error.message : '' })
      return
    }
    if (newRow) create?.(additions)
    else commit(edits)
  }

  return {
    setSelection,
    bounds,
    filling,
    getRange,
    clear,
    selectByPointer,
    startFill,
    fillSelection,
    copy,
    paste,
  }
}
