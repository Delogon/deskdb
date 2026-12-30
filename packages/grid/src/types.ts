import type { ReactNode } from 'react'

export interface SelectOption {
  id: string
  name: string
  color?: string
}

export interface SelectEditorLabels {
  select: (column: string) => string
  filter: (column: string) => string
  find: string
  findOrCreate: string
  clear: string
  empty: string
  done: string
  create: (name: string) => string
  createFailed: string
}

export interface GridUser {
  id: string
  name: string
  email?: string
}

/** The configuration of a link field, as the server reports it. */
export interface LinkFieldOptions {
  /** Stable id of the table whose records are linked. */
  targetTableId: string
  /** Whether each linked record may appear in one list only (oneToMany) or in many. */
  relation: 'oneToMany' | 'manyToMany'
  /** What deleting a linked record does to the records that link to it. */
  deleteBehavior: 'clearReference' | 'blockDelete'
  /** True when the field links records of its own table. */
  selfLink: boolean
}

/** One record another record can be linked to. */
export interface LinkRecord {
  id: string
  /** The display label: the primary value, or the untitled placeholder when it is blank. */
  label: string
  /** Records that already hold this record in a one-to-many link, when known. */
  claimedBy?: readonly string[]
}

/** A page of records a link field can link to. */
export interface LinkRecordPage {
  records: LinkRecord[]
  /** True when more records match than are listed. */
  more?: boolean
}

/** Words of the link editor. The app passes its own so they follow the locale. */
export interface LinkEditorLabels {
  dialog: (column: string) => string
  search: string
  placeholder: string
  loading: string
  empty: string
  more: string
  failed: string
  create: (name: string) => string
  creating: string
  createFailed: string
  unlink: (name: string) => string
  unlinkAll: string
  done: string
  add: string
  none: string
  claimed: string
  self: string
  limit: string
}

export interface GridColumn {
  id: string
  name: string
  type: string
  description?: string
  readOnly?: boolean
  isPrimary?: boolean
  required?: boolean
  unique?: boolean
  defaultValue?: unknown
  width?: number
  options?: Record<string, unknown>
  /** The typed options of a link field. Falls back to `options` when absent. */
  link?: LinkFieldOptions
  /** Display labels of linked records by record id, for a link field. */
  linkLabels?: Readonly<Record<string, string>>
  /**
   * Set while the field's type is converted in the background: the text that
   * says so and how far it has come, when known.
   */
  converting?: { label: string; percent?: number }
}

export interface GridRow {
  id: string
  values: Record<string, unknown>
  rowColor?: string
  cellColors?: Readonly<Record<string, string>>
  evaluationErrors?: Readonly<Record<string, { message: string }>>
}

export interface CellPosition {
  rowIndex: number
  colIndex: number
}

export interface CellRenderContext {
  value: unknown
  column: GridColumn
  row: GridRow
  focused: boolean
  editing: boolean
  wrapText?: boolean
  users?: readonly GridUser[]
  /** Commits an immediate value change without opening a text editor (e.g. checkbox). */
  commit: (value: unknown) => void
  openRecord?: () => void
}

export interface CellEditContext {
  value: unknown
  initialInput?: string
  column: GridColumn
  row: GridRow
  users?: readonly GridUser[]
  selectEditorLabels?: SelectEditorLabels
  onCreateSelectOption?: (columnId: string, name: string) => Promise<SelectOption | null>
  /** Searches the records a link field can link to; absent means the field is read-only in practice. */
  searchLinkRecords?: (columnId: string, query: string) => Promise<LinkRecordPage>
  /** Creates a record in the linked table and returns it; absent hides inline creation. */
  createLinkRecord?: (columnId: string, text: string) => Promise<LinkRecord | null>
  linkEditorLabels?: LinkEditorLabels
  commit: (value: unknown, move?: 'down' | 'right' | 'left' | 'none') => void
  cancel: () => void
}

export interface FieldCellPlugin {
  render: (ctx: CellRenderContext) => ReactNode
  editor?: (ctx: CellEditContext) => ReactNode
  /** Value used when the user presses Delete/Backspace on the focused cell. */
  emptyValue?: unknown
  /** Optional alignment hint for cell contents. */
  align?: 'left' | 'right' | 'center'
}

export type CellRegistry = Record<string, FieldCellPlugin>

export interface GridCellEdit {
  rowId: string
  columnId: string
  value: unknown
}

export interface GridCellSaveError {
  message: string
  value: unknown
  retry: () => void
  revert: () => void
}

export type GridClipboardError = { kind: 'doesNotFit' } | { kind: 'invalid'; column: string }

export interface GridGroupHeader {
  id: string
  beforeRow: number
  level: number
  field: string
  value: string
  count: number
  collapsed: boolean
  canAdd: boolean
  loadedCount: boolean
  color?: string
  summaries?: Readonly<Record<string, string>>
}

export interface GridGroupLabels {
  toggle: (field: string, value: string, collapsed: boolean) => string
  count: (count: number, loadedOnly: boolean) => string
  add: (field: string, value: string) => string
}

/** Words of the accessibility features. The app passes its own so they follow the locale. */
export interface GridA11yLabels {
  /** Live-region announcement after one cell was edited. */
  cellUpdated: (column: string, row: number, value: string) => string
  /** Live-region announcement after several cells were edited at once. */
  cellsUpdated: (count: number) => string
  /** Summary of changes that arrived from realtime or another edit. */
  recordsChanged: (added: number, updated: number, removed: number) => string
  /** Caption of the screen reader table: which records are shown. */
  showing: (from: number, to: number, total: number) => string
  pageStatus: (page: number, pages: number) => string
  previousPage: string
  nextPage: string
  pagination: string
  selectRow: (row: number) => string
  selectAll: string
  empty: string
  checked: string
  unchecked: string
  actions: string
  /** Announced after Ctrl+D or Ctrl+R filled cells. */
  filled: (count: number) => string
  /** Announced when a column was moved with the keyboard. */
  columnMoved: (column: string, position: number, total: number) => string
  /** Accessible name of the button that moves a column to the left. */
  moveColumnLeft: (column: string) => string
  moveColumnRight: (column: string) => string
}

export const defaultGridA11yLabels: GridA11yLabels = {
  cellUpdated: (column, row, value) => `${column}, row ${row}, updated to ${value || 'empty'}`,
  cellsUpdated: (count) => `${count} cells updated`,
  recordsChanged: (added, updated, removed) => {
    const parts: string[] = []
    if (added) parts.push(`${added} added`)
    if (updated) parts.push(`${updated} updated`)
    if (removed) parts.push(`${removed} removed`)
    return `Records changed: ${parts.join(', ')}`
  },
  showing: (from, to, total) => `Showing records ${from} to ${to} of ${total}`,
  pageStatus: (page, pages) => `Page ${page} of ${pages}`,
  previousPage: 'Previous page',
  nextPage: 'Next page',
  pagination: 'Pages',
  selectRow: (row) => `Select row ${row}`,
  selectAll: 'Select all records on this page',
  empty: 'Empty',
  checked: 'Checked',
  unchecked: 'Not checked',
  actions: 'Actions',
  filled: (count) => `${count} cells filled`,
  columnMoved: (column, position, total) => `${column} moved to position ${position} of ${total}`,
  moveColumnLeft: (column) => `Move ${column} left`,
  moveColumnRight: (column) => `Move ${column} right`,
}

/**
 * Every word the grid shows that is not data. The app builds one bundle from
 * its catalogue; anything left out falls back to `defaultGridLabels`.
 */
export interface GridLabels {
  summary: { title: string; control: (column: string) => string }
  group: GridGroupLabels
  expandRecord: (rowNumber: number) => string
  /** Shown beside the new row when pasting could add rows. */
  newRowPasteHint?: string
  /** The select editor falls back to its own English words when this is left out. */
  select?: SelectEditorLabels
  /** The link editor falls back to its own English words when this is left out. */
  link?: LinkEditorLabels
  retrySave: string
  revertSave: string
  addRow: string
  addColumn: string
  /** Optional unit label for the footer row count, e.g. "records". */
  recordCount?: string
  /** The footer's count of columns, e.g. "4 fields". */
  fieldCount?: (count: number) => string
  a11y: GridA11yLabels
}

export const defaultGridLabels: GridLabels = {
  summary: { title: 'Column summaries', control: (column) => `Summary for ${column}` },
  group: {
    toggle: (field, value, collapsed) =>
      `${collapsed ? 'Expand' : 'Collapse'} ${field} group ${value}`,
    count: (count, loadedOnly) => `${count} ${loadedOnly ? 'loaded ' : ''}records`,
    add: (field, value) => `Add record to ${field} group ${value}`,
  },
  expandRecord: (row) => `Expand record ${row}`,
  retrySave: 'Retry',
  revertSave: 'Revert',
  addRow: 'Add record',
  addColumn: 'Add field',
  a11y: defaultGridA11yLabels,
}

export interface GridSummaryColumn {
  options: readonly { operator: string; label: string }[]
  operator?: string
  value?: string
}

export interface GridProps {
  columns: readonly GridColumn[]
  rows: readonly GridRow[]
  totalCount?: number
  /**
   * How the total reads when it is not an exact number, such as "about 2.1
   * million" or "10,000+" on a large table. Replaces the formatted count.
   */
  totalText?: string
  /** Tells what totalText means, for a tooltip on the count. */
  totalTitle?: string
  rowHeight?: number
  summaryColumns?: Readonly<Record<string, GridSummaryColumn>>
  onSummaryChange?: (columnId: string, operator: string) => void
  groupHeaders?: readonly GridGroupHeader[]
  onToggleGroup?: (id: string) => void
  onAddToGroup?: (id: string) => void
  /** Leading columns to pin while there is room for scrolling. */
  frozenColumnCount?: number
  defaultColumnWidth?: number
  cellRegistry?: CellRegistry
  users?: readonly GridUser[]
  selectedRowIds?: ReadonlySet<string>
  onSelectionChange?: (selected: Set<string>) => void
  onExpandRecord?: (rowId: string) => void
  onCommitCell?: (rowId: string, columnId: string, value: unknown) => void
  onCommitCells?: (edits: GridCellEdit[]) => void
  searchTerm?: string
  onFind?: () => void
  onPasteNewRows?: (rows: Record<string, unknown>[]) => void
  onUploadFiles?: (rowId: string, columnId: string, files: File[]) => void
  onClipboardError?: (error: GridClipboardError) => void
  onCreateSelectOption?: (columnId: string, name: string) => Promise<SelectOption | null>
  /** Searches the records a link field can link to, by column id. */
  searchLinkRecords?: (columnId: string, query: string) => Promise<LinkRecordPage>
  /** Creates a record in the table a link field points at, when the user may create records. */
  createLinkRecord?: (columnId: string, text: string) => Promise<LinkRecord | null>
  onAddRow?: () => void
  onAddColumn?: () => void
  onColumnResize?: (columnId: string, width: number) => void
  onColumnReorder?: (orderedColumnIds: string[]) => void
  onHeaderMenu?: (column: GridColumn, anchorRect: DOMRect) => void
  /** Inline save errors keyed by `${rowId}:${columnId}`. */
  cellErrors?: ReadonlyMap<string, GridCellSaveError>
  onLoadMore?: () => void
  hasMore?: boolean
  loadingMore?: boolean
  initialScroll?: { left: number; top: number }
  onScrollPositionChange?: (position: { left: number; top: number }) => void
  /** Accessible name for the grid region. */
  ariaLabel?: string
  /** The words around the grid; see `defaultGridLabels`. */
  labels?: Partial<GridLabels>
  emptyMessage?: string
  addRowShortcut?: string
  /**
   * For a grid that is one part of a longer page: it is a single stop in the
   * tab order. Tab and Shift+Tab leave it, the arrow keys move between cells,
   * and Space opens the record of the focused cell.
   */
  tabLeaves?: boolean
  /**
   * Screen reader mode: render a paged, non-virtualised table with real
   * headers and live-region summaries instead of the virtualised grid.
   */
  screenReaderMode?: boolean
  /** Records per page in screen reader mode. */
  screenReaderPageSize?: number
  /** Called when the person asks for the keyboard shortcut help (`?` or Ctrl+/). */
  onShowKeyboardHelp?: () => void
  /** Initial viewport fallback dimensions (useful for tests/SSR before ResizeObserver fires). */
  initialRect?: { width: number; height: number }
}
