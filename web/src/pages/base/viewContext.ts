import type {
  CellRegistry,
  GridCellEdit,
  GridCellSaveError,
  GridClipboardError,
  GridColumn,
  GridGroupHeader,
  GridGroupLabels,
  GridRow,
  GridSummaryColumn,
  GridUser,
  LinkRecord,
  LinkRecordPage,
  SelectOption,
} from '@deskdb/grid'
import type { ReactNode } from 'react'
import type { GalleryFit } from '../../components/RecordCollectionViews'
import type { Filter, Sort } from '../../lib/api/generated'
import type { View } from '../../lib/api/queries'
import type { AttachmentCellPath } from '../../lib/attachments'
import type { CalendarLayout } from '../../lib/calendar'
import type { RowHeight, ViewConfig } from '../../lib/viewConfig'
import type { ScrollPosition } from '../../lib/viewLocation'

type Save = (
  edit: (config: ViewConfig) => ViewConfig,
  showError?: boolean,
) => Promise<void> | undefined

/** What the grid kind needs beyond what every kind gets. */
export interface GridState {
  totalCount?: number
  totalText?: string
  totalTitle?: string
  summaryColumns: Readonly<Record<string, GridSummaryColumn>>
  rowHeight: RowHeight
  frozenColumnCount: number
  cellRegistry: CellRegistry
  selectedRowIds: ReadonlySet<string>
  onSelectionChange: (ids: Set<string>) => void
  onPasteNewRows?: (rows: Record<string, unknown>[]) => void
  onUploadFiles?: (rowId: string, columnId: string, files: File[]) => void
  onClipboardError: (error: GridClipboardError) => void
  onCreateSelectOption?: (columnId: string, name: string) => Promise<SelectOption | null>
  searchLinkRecords: (columnId: string, query: string) => Promise<LinkRecordPage>
  createLinkRecord?: (columnId: string, text: string) => Promise<LinkRecord | null>
  onAddRow?: () => void
  onAddColumn?: () => void
  onColumnReorder?: (orderedColumnIds: string[]) => void
  onHeaderMenu?: (column: GridColumn, anchorRect: DOMRect) => void
  cellErrors: ReadonlyMap<string, GridCellSaveError>
  ariaLabel: string
  onFind: () => void
  matching?: string
  screenReaderMode: boolean
  onShowKeyboardHelp: () => void
}

/** What the open view's body is given: the page's data and its ways to change it. */
export interface ViewContext {
  baseId: string
  tableId: string
  view: View
  config: ViewConfig
  /** Every field as a column, with the names of linked records. */
  columns: GridColumn[]
  /** The columns the view shows. */
  visibleColumns: GridColumn[]
  /** Every field as a column, as the table has it. */
  fieldColumns: GridColumn[]
  attachmentColumns: GridColumn[]
  users?: readonly GridUser[]
  canWrite: boolean
  rows: GridRow[]
  filter?: Filter
  sorts: Sort[]
  search: string
  workspaceTimeZone?: string
  /** The scroll position the view opens at, and where it reports the new one. */
  scroll: { key: string; initial?: ScrollPosition; onChange: (position: ScrollPosition) => void }
  paging: { hasMore: boolean; loadingMore: boolean; loadMore: () => void }
  save: Save
  openRecord: (id?: string) => void
  openRecordInTable: (tableId: string, record: string) => void
  commitCells: (edits: GridCellEdit[]) => void
  addAndOpen: (values: Record<string, unknown>) => void
  /** Creates a record from the form; absent when the person may not write. */
  createFormRecord?: (values: Record<string, unknown>) => Promise<string>
  uploadAttachments: (path: AttachmentCellPath, files: File[]) => Promise<void>
  renderCover: (row: GridRow, field: GridColumn | undefined, fit?: GalleryFit) => ReactNode
  kanban: { field?: GridColumn; coverField?: GridColumn; counts: ReadonlyMap<string, number> }
  calendar: {
    fields: GridColumn[]
    start?: GridColumn
    end?: GridColumn
    layout: CalendarLayout
    focus: Date
    days: Date[]
    /** Whether the person (or a jump) has chosen a month for this view. */
    positioned: boolean
    /** Set when the calendar moved by itself to a month that has records. */
    jump?: { from: Date; to: Date }
    setFocus: (date: Date) => void
    moveRecord: (row: GridRow, days: number) => void
  }
  galleryCoverField?: GridColumn
  grouping: {
    rows: GridRow[]
    headers: GridGroupHeader[]
    labels: GridGroupLabels
    toggle: (id: string) => void
    addTo: (id: string) => void
  }
  /** Only the grid kind reads this. */
  grid: GridState
}
