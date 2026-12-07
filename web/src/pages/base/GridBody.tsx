import { Grid } from '@deskdb/grid'
import { SearchMatchingHint } from '../../components/SearchMatchingHint'
import { useGridLabels } from '../../lib/gridLabels'
import { useI18n } from '../../lib/i18n'
import { ROW_HEIGHTS } from '../../lib/viewConfig'
import type { ViewContext } from './viewContext'

/** The grid kind: the records as a spreadsheet. */
export function GridBody({ ctx }: { ctx: ViewContext }) {
  const { t } = useI18n()
  const labels = useGridLabels()
  const { grid, view, canWrite } = ctx
  return (
    <>
      <SearchMatchingHint matching={grid.matching} />
      <Grid
        key={`grid-${ctx.scroll.key}`}
        columns={ctx.visibleColumns}
        rows={ctx.grouping.rows}
        groupHeaders={ctx.grouping.headers}
        onToggleGroup={ctx.grouping.toggle}
        onAddToGroup={canWrite ? ctx.grouping.addTo : undefined}
        totalCount={grid.totalCount}
        totalText={grid.totalText}
        totalTitle={grid.totalTitle}
        summaryColumns={grid.summaryColumns}
        onSummaryChange={
          view.locked
            ? undefined
            : (fieldId, operator) =>
                ctx.save((config) => {
                  const summaries = (config.summaries ?? []).filter(
                    (item) => item.fieldId !== fieldId,
                  )
                  return {
                    ...config,
                    summaries: operator ? [...summaries, { fieldId, operator }] : summaries,
                  }
                })
        }
        rowHeight={ROW_HEIGHTS[grid.rowHeight]}
        frozenColumnCount={grid.frozenColumnCount}
        cellRegistry={grid.cellRegistry}
        users={ctx.users}
        selectedRowIds={grid.selectedRowIds}
        onSelectionChange={grid.onSelectionChange}
        onExpandRecord={ctx.openRecord}
        onCommitCell={
          canWrite
            ? (rowId, columnId, value) => ctx.commitCells([{ rowId, columnId, value }])
            : undefined
        }
        onCommitCells={canWrite ? ctx.commitCells : undefined}
        onPasteNewRows={grid.onPasteNewRows}
        onUploadFiles={grid.onUploadFiles}
        onClipboardError={grid.onClipboardError}
        onCreateSelectOption={grid.onCreateSelectOption}
        searchLinkRecords={grid.searchLinkRecords}
        createLinkRecord={grid.createLinkRecord}
        onAddRow={grid.onAddRow}
        onAddColumn={grid.onAddColumn}
        onColumnResize={
          view.locked
            ? undefined
            : (columnId, width) =>
                ctx.save((config) => ({
                  ...config,
                  columns: {
                    ...config.columns,
                    sizes: { ...config.columns?.sizes, [columnId]: width },
                  },
                }))
        }
        onColumnReorder={grid.onColumnReorder}
        onHeaderMenu={grid.onHeaderMenu}
        cellErrors={grid.cellErrors}
        onLoadMore={ctx.paging.loadMore}
        initialScroll={ctx.scroll.initial}
        onScrollPositionChange={ctx.scroll.onChange}
        hasMore={ctx.paging.hasMore}
        loadingMore={ctx.paging.loadingMore}
        ariaLabel={grid.ariaLabel}
        searchTerm={ctx.search}
        onFind={grid.onFind}
        emptyMessage={
          ctx.search || ctx.filter ? t.gridNoMatches : canWrite ? t.noRecords : t.noRecordsReadOnly
        }
        addRowShortcut="⇧↵"
        labels={labels}
        screenReaderMode={grid.screenReaderMode}
        onShowKeyboardHelp={grid.onShowKeyboardHelp}
      />
    </>
  )
}
