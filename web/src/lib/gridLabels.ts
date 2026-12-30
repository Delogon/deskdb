import type { GridLabels, LinkEditorLabels, SelectEditorLabels } from '@deskdb/grid'
import { useMemo } from 'react'
import { fill, useI18n } from './i18n'

/** The grid's words from the catalogue, built once per locale. */
export type AppGridLabels = GridLabels & { select: SelectEditorLabels; link: LinkEditorLabels }

export function useGridLabels(): AppGridLabels {
  const { t } = useI18n()
  return useMemo(
    () => ({
      summary: { title: t.gridSummaries, control: (column) => fill(t.gridSummaryFor, { column }) },
      group: {
        toggle: (field, value, collapsed) =>
          fill(collapsed ? t.gridGroupExpand : t.gridGroupCollapse, { field, value }),
        count: (count, loadedOnly) =>
          fill(loadedOnly ? t.gridGroupLoadedCount : t.gridGroupCount, { count }),
        add: (field, value) => fill(t.gridGroupAddRecord, { field, value }),
      },
      expandRecord: (row) => fill(t.gridDrawerExpand, { row: String(row) }),
      newRowPasteHint: t.gridNewRowPasteHint,
      select: {
        select: (column) => fill(t.selectCell, { column }),
        filter: (column) => fill(t.filterSelectCell, { column }),
        find: t.findSelectOption,
        findOrCreate: t.findOrCreateSelectOption,
        clear: t.clearSelectCell,
        empty: t.noMatchingSelectOptions,
        done: t.doneSelectCell,
        create: (name) => fill(t.createSelectOption, { name }),
        createFailed: t.createSelectOptionFailed,
      },
      link: {
        dialog: (column) => fill(t.linkDialog, { column }),
        search: t.linkSearch,
        placeholder: t.linkSearchPlaceholder,
        loading: t.loading,
        empty: t.linkEmpty,
        more: t.linkMore,
        failed: t.linkFailed,
        create: (name) => fill(t.linkCreate, { name }),
        creating: t.linkCreating,
        createFailed: t.linkCreateFailed,
        unlink: (name) => fill(t.linkUnlink, { name }),
        unlinkAll: t.linkUnlinkAll,
        done: t.doneSelectCell,
        add: t.linkAdd,
        none: t.linkNone,
        claimed: t.linkClaimed,
        self: t.linkSelf,
        limit: t.linkLimit,
      },
      retrySave: t.retry,
      revertSave: t.gridRevert,
      addRow: t.addRecord,
      addColumn: t.addField,
      recordCount: t.records,
      fieldCount: (count) =>
        count === 1 ? t.gridFieldCountOne : fill(t.gridFieldCount, { count }),
      a11y: {
        cellUpdated: (column, row, value) =>
          fill(t.a11yCellUpdated, { column, row, value: value || t.a11yEmptyCell }),
        cellsUpdated: (count) => fill(t.a11yCellsUpdated, { count }),
        recordsChanged: (added, updated, removed) =>
          fill(t.a11yRecordsChanged, {
            changes: [
              added ? fill(t.a11yAdded, { count: added }) : '',
              updated ? fill(t.a11yUpdated, { count: updated }) : '',
              removed ? fill(t.a11yRemoved, { count: removed }) : '',
            ]
              .filter(Boolean)
              .join(', '),
          }),
        showing: (from, to, total) => fill(t.a11yShowing, { from, to, total }),
        pageStatus: (page, pages) => fill(t.a11yPageStatus, { page, pages }),
        previousPage: t.a11yPreviousPage,
        nextPage: t.a11yNextPage,
        pagination: t.a11yPages,
        selectRow: (row) => fill(t.a11ySelectRow, { row }),
        selectAll: t.a11ySelectAll,
        empty: t.a11yEmptyCell,
        checked: t.a11yChecked,
        unchecked: t.a11yUnchecked,
        actions: t.a11yActions,
        filled: (count) => fill(t.a11yFilled, { count }),
        columnMoved: (column, position, total) =>
          fill(t.a11yColumnMoved, { column, position, total }),
        moveColumnLeft: (column) => `${t.fieldMoveLeft}: ${column}`,
        moveColumnRight: (column) => `${t.fieldMoveRight}: ${column}`,
      },
    }),
    [t],
  )
}
