import { formatClipboardCell, parseClipboardCell, seriesValue } from './clipboard.ts'
import type { CellPosition, GridCellEdit, GridColumn, GridRow, GridUser } from './types.ts'

export interface CellSelection {
  anchor: CellPosition
  end: CellPosition
}

export interface CellRange {
  top: number
  bottom: number
  left: number
  right: number
}

export function selectionRange(selection: CellSelection): CellRange {
  return {
    top: Math.min(selection.anchor.rowIndex, selection.end.rowIndex),
    bottom: Math.max(selection.anchor.rowIndex, selection.end.rowIndex),
    left: Math.min(selection.anchor.colIndex, selection.end.colIndex),
    right: Math.max(selection.anchor.colIndex, selection.end.colIndex),
  }
}

export function includesCell(range: CellRange, row: number, col: number): boolean {
  return row >= range.top && row <= range.bottom && col >= range.left && col <= range.right
}

export function positions(range: CellRange): Iterable<CellPosition> {
  return {
    *[Symbol.iterator]() {
      for (let rowIndex = range.top; rowIndex <= range.bottom; rowIndex += 1) {
        for (let colIndex = range.left; colIndex <= range.right; colIndex += 1) {
          yield { rowIndex, colIndex }
        }
      }
    },
  }
}

export function fillArea(range: CellRange, target: CellPosition): CellRange | null {
  const { rowIndex, colIndex } = target
  const vertical = Math.max(range.top - rowIndex, rowIndex - range.bottom)
  const horizontal = Math.max(range.left - colIndex, colIndex - range.right)
  if (vertical <= 0 && horizontal <= 0) return null
  if (vertical >= horizontal) {
    return rowIndex < range.top
      ? { ...range, top: rowIndex, bottom: range.top - 1 }
      : { ...range, top: range.bottom + 1, bottom: rowIndex }
  }
  return colIndex < range.left
    ? { ...range, left: colIndex, right: range.left - 1 }
    : { ...range, left: range.right + 1, right: colIndex }
}

// A copied number is in machine form; text typed into a text field is not.
const readingOf = (from: GridColumn) => ({
  plain: ['number', 'formula', 'rollup', 'lookup', 'autoNumber', 'rating'].includes(from.type),
})

export function fillEdits(
  source: CellRange,
  area: CellRange,
  columns: readonly GridColumn[],
  rows: readonly GridRow[],
  users: readonly GridUser[] | undefined,
): GridCellEdit[] {
  const vertical = area.left === source.left && area.right === source.right
  const edits: GridCellEdit[] = []
  const sequences = new Map<number, unknown[]>()
  for (const { rowIndex, colIndex } of positions(area)) {
    const row = rows[rowIndex]
    const column = columns[colIndex]
    if (!row || !column || column.readOnly) continue
    const key = vertical ? colIndex : rowIndex
    let values = sequences.get(key)
    if (!values) {
      values = vertical
        ? rows.slice(source.top, source.bottom + 1).map((item) => item.values[column.id])
        : columns.slice(source.left, source.right + 1).map((col) => row.values[col.id])
      sequences.set(key, values)
    }
    const index = vertical ? rowIndex - source.top : colIndex - source.left
    const repeatIndex = ((index % values.length) + values.length) % values.length
    const from = vertical ? column : columns[source.left + repeatIndex]
    const sameSeries =
      vertical ||
      columns.slice(source.left, source.right + 1).every((col) => col.type === column.type)
    let value =
      from && from.id !== column.id && !sameSeries
        ? parseClipboardCell(
            formatClipboardCell(values[repeatIndex], from, users),
            column,
            users,
            readingOf(from),
          )
        : seriesValue(values, index, column.type)
    if (
      from &&
      from.id !== column.id &&
      sameSeries &&
      (column.type === 'singleSelect' || column.type === 'multiSelect')
    ) {
      value = parseClipboardCell(formatClipboardCell(value, from, users), column, users)
    }
    edits.push({ rowId: row.id, columnId: column.id, value: value ?? null })
  }
  return edits
}

export function positionOf(element: Element | null): CellPosition | null {
  const location = element?.closest<HTMLElement>('[data-grid-cell]')?.dataset.gridCell
  if (!location) return null
  const [rowIndex, colIndex] = location.split(':').map(Number)
  if (rowIndex === undefined || colIndex === undefined) return null
  return { rowIndex, colIndex }
}
