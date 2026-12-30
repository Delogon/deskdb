import type { VirtualItem } from '@tanstack/react-virtual'
import type { CellRange } from './range.ts'
import type {
  CellPosition,
  CellRegistry,
  GridColumn,
  GridLabels,
  GridProps,
  GridUser,
} from './types.ts'
import type { EditingCell } from './useCellEditing.ts'
import type { useGridRange } from './useGridRange.ts'

/** What the body rows and cells read from the grid: state, callbacks and labels. */
export interface GridBodyEnv {
  columns: readonly GridColumn[]
  virtualColumns: readonly VirtualItem[]
  pinnedCount: number
  cellRegistry: CellRegistry
  focused: CellPosition | null
  editing: EditingCell | null
  selectedRange: CellRange | null
  filling: CellRange | null
  onCommitCells?: GridProps['onCommitCells']
  onCommitCell?: GridProps['onCommitCell']
  searchWord?: string
  users?: readonly GridUser[]
  cellErrors?: GridProps['cellErrors']
  gridRange: ReturnType<typeof useGridRange>
  setFocused: (cell: CellPosition | null) => void
  setGridSelection: ReturnType<typeof useGridRange>['setSelection']
  setEditing: (editing: EditingCell | null) => void
  startEditing: (rowIndex: number, colIndex: number, initialInput?: string) => void
  commitEdit: (
    rowIndex: number,
    colIndex: number,
    value: unknown,
    move?: 'down' | 'right' | 'left' | 'none',
  ) => void
  focusCell: (rowIndex: number, colIndex: number) => void
  handleCellKeyDown: (e: React.KeyboardEvent, rowIndex: number, colIndex: number) => void
  labels: GridLabels
  rowHeight: number
  onUploadFiles?: GridProps['onUploadFiles']
  onCreateSelectOption?: GridProps['onCreateSelectOption']
  searchLinkRecords?: GridProps['searchLinkRecords']
  createLinkRecord?: GridProps['createLinkRecord']
  onExpandRecord?: GridProps['onExpandRecord']
  onSelectionChange?: GridProps['onSelectionChange']
  toggleRowSelection: (rowIndex: number, shiftKey: boolean) => void
  /** The grid is a single tab stop: nothing but its cells takes Tab. */
  tabLeaves: boolean
}
