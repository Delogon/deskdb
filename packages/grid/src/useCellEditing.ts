import { useCallback } from 'react'
import { formatClipboardCell } from './clipboard.ts'
import type {
  CellPosition,
  CellRegistry,
  GridCellSaveError,
  GridColumn,
  GridLabels,
  GridRow,
  GridUser,
} from './types.ts'

export interface EditingCell {
  rowIndex: number
  colIndex: number
  initialInput?: string
}

interface CellEditingOptions {
  columns: readonly GridColumn[]
  rows: readonly GridRow[]
  users?: readonly GridUser[]
  cellRegistry: CellRegistry
  cellErrors?: ReadonlyMap<string, GridCellSaveError>
  a11yLabels: GridLabels['a11y']
  onCommitCell?: (rowId: string, columnId: string, value: unknown) => void
  onExpandRecord?: (rowId: string) => void
  announce: (message: string) => void
  focusCell: (rowIndex: number, colIndex: number) => void
  setFocused: (cell: CellPosition | null) => void
  setEditing: (editing: EditingCell | null) => void
}

/** Opens a cell editor and commits or cancels it, moving the focus on after a commit. */
export function useCellEditing({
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
}: CellEditingOptions) {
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
    [columns, rows, cellRegistry, onCommitCell, cellErrors, onExpandRecord, setEditing, setFocused],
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
    [rows, columns, onCommitCell, focusCell, cellErrors, announce, a11yLabels, users, setEditing],
  )

  return { startEditing, commitEdit }
}
