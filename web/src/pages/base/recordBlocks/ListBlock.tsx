import { Grid, type GridCellEdit, type GridCellSaveError } from '@deskdb/grid'
import { useEffect, useMemo, useState } from 'react'
import { useToast } from '../../../components/Toast'
import { Button } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import { useGridLabels } from '../../../lib/gridLabels'
import { useI18n } from '../../../lib/i18n'
import { cellKey } from '../../../lib/useRecordEditing'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from '../blocks/types'
import { useCellRegistry } from '../useCellRegistry'
import { BlockFrame, Empty, LoadMore } from './BlockFrame'
import { emptyText } from './emptyText'
import { useTitleRoom } from './narrow'
import { RecordPeek, useBlockPicker, useBlockWrites } from './RecordPeek'
import { pick, recordsResult, useBlockRecords, useBlockTable } from './records'

/** The record a select variable holds. */
const chosen = (value: unknown) => (typeof value === 'string' ? value : undefined)

export default function ListBlock({
  block,
  props,
  result,
  variables,
  setVariable,
  refresh,
}: BlockComponentProps<'list'>) {
  const { t } = useI18n()
  const text = usePageText()
  const { notify } = useToast()
  const labels = useGridLabels()
  const data = recordsResult(result)
  const more = useBlockRecords(block.id, data, variables)
  const table = useBlockTable(props.tableId, more.records)
  const writes = useBlockWrites(props.tableId, refresh)
  const picker = useBlockPicker(props.tableId, table)
  const registry = useCellRegistry(props.tableId)
  const [open, setOpen] = useState<string>()
  // What was typed and not yet read back.
  const [typed, setTyped] = useState<readonly GridCellEdit[]>([])
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new answer replaces what was typed
  useEffect(() => setTyped([]), [data.records])

  const editable = props.editable === true && table.canWrite
  const columns = useMemo(() => {
    const shown = pick(
      table.columns,
      data.fieldIds?.filter((id) => props.fieldIds?.includes(id)),
    )
    const ordered = pick(shown, props.fieldIds)
    return editable ? ordered : ordered.map((column) => ({ ...column, readOnly: true }))
  }, [table.columns, data.fieldIds, props.fieldIds, editable])
  const [sizer, titleWidth] = useTitleRoom()
  const sized = useMemo(
    () =>
      titleWidth
        ? columns.map((column) => (column.isPrimary ? { ...column, width: titleWidth } : column))
        : columns,
    [columns, titleWidth],
  )
  const rows = useMemo(
    () =>
      typed.length
        ? table.rows.map((row) => {
            const mine = typed.filter((edit) => edit.rowId === row.id)
            if (!mine.length) return row
            const values = Object.fromEntries(mine.map((edit) => [edit.columnId, edit.value]))
            return { ...row, values: { ...row.values, ...values } }
          })
        : table.rows,
    [table.rows, typed],
  )

  const commit = (edits: GridCellEdit[]) => {
    if (!editable) return
    setTyped((current) => [...current, ...edits])
    writes.save(edits).catch((error) => {
      setTyped((current) => current.filter((edit) => !edits.includes(edit)))
      notify(describeError(error), 'error')
    })
  }
  const cellErrors = new Map<string, GridCellSaveError>()
  for (const failure of writes.edits.failures) {
    for (const edit of failure.edits) {
      cellErrors.set(cellKey(edit), {
        message: failure.message,
        value: edit.value,
        retry: () => commit(failure.edits),
        revert: () => writes.edits.revert(failure),
      })
    }
  }

  const selected = props.select ? chosen(variables[props.select]) : undefined
  const select = (target: EventTarget) => {
    if (!props.select || !(target instanceof Element)) return
    const cell = target.closest<HTMLElement>('[data-grid-cell],[data-grid-row-index]')
    if (!cell) return
    const index = Number(cell.dataset.gridCell?.split(':')[0] ?? cell.dataset.gridRowIndex)
    const row = rows[index]
    if (row) setVariable(props.select, row.id)
  }

  return (
    <BlockFrame
      title={props.title}
      dropped={data.dropped}
      filterIncomplete={data.filterIncomplete}
      fill
      actions={
        selected && rows.some((row) => row.id === selected) ? (
          <Button variant="quiet" onClick={() => setOpen(selected)}>
            {text.pageOpenRecord}
          </Button>
        ) : undefined
      }
    >
      {table.error ? (
        <Empty>{describeError(table.error)}</Empty>
      ) : !table.table ? (
        <Empty>{t.loading}</Empty>
      ) : rows.length === 0 ? (
        <Empty>
          {emptyText(text, table.table.name, props.filter, variables, table.columns, table.users)}
        </Empty>
      ) : (
        // biome-ignore lint/a11y/noStaticElementInteractions: the cells inside are the controls
        <div
          ref={sizer}
          className="min-h-0 flex-1"
          onClick={(event) => select(event.target)}
          onKeyDown={(event) => {
            if (event.key === 'Enter') select(event.target)
          }}
        >
          <Grid
            ariaLabel={props.title || table.table.name}
            tabLeaves
            columns={sized}
            rows={rows}
            users={table.users}
            labels={labels}
            cellRegistry={registry}
            selectedRowIds={selected ? new Set([selected]) : undefined}
            onExpandRecord={setOpen}
            onCommitCell={(rowId, columnId, value) => commit([{ rowId, columnId, value }])}
            onCommitCells={commit}
            onUploadFiles={
              editable
                ? (recordId, fieldId, files) =>
                    void writes
                      .uploadAttachments({ tableId: props.tableId, recordId, fieldId }, files)
                      .catch((error) => notify(describeError(error), 'error'))
                : undefined
            }
            searchLinkRecords={picker.search}
            createLinkRecord={picker.create}
            cellErrors={cellErrors}
            onLoadMore={more.loadMore}
            hasMore={more.hasMore}
            loadingMore={more.loadingMore}
          />
        </div>
      )}
      {rows.length ? <LoadMore {...more} /> : null}
      <RecordPeek
        tableId={props.tableId}
        recordId={open}
        ids={rows.map((row) => row.id)}
        onOpen={setOpen}
        onWritten={refresh}
      />
    </BlockFrame>
  )
}
