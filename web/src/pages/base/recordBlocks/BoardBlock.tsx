import { useState } from 'react'
import { AttachmentCover } from '../../../components/AttachmentField'
import { KanbanView } from '../../../components/KanbanView'
import { useToast } from '../../../components/Toast'
import { Button } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from '../blocks/types'
import { BlockFrame, Empty, LoadMore } from './BlockFrame'
import { emptyText } from './emptyText'
import { RecordPeek, useBlockWrites } from './RecordPeek'
import { pick, recordsResult, useBlockRecords, useBlockTable } from './records'

const none = () => {}

export default function BoardBlock({
  block,
  name,
  props,
  result,
  variables,
  setVariable,
  refresh,
}: BlockComponentProps<'board'>) {
  const { t } = useI18n()
  const text = usePageText()
  const { notify } = useToast()
  const data = recordsResult(result)
  const more = useBlockRecords(block.id, data, variables)
  const table = useBlockTable(props.tableId, more.records)
  const writes = useBlockWrites(props.tableId, refresh)
  const [open, setOpen] = useState<string>()
  // A card stands where it was dropped until the answer says so.
  const [moved, setMoved] = useState<{ before: unknown; values: Record<string, string | null> }>()
  const pending = moved && moved.before === data.records ? moved.values : {}

  const groupBy = table.columns.find((column) => column.id === props.groupFieldId)
  const editable = props.editable === true && table.canWrite && groupBy?.readOnly === false
  const primary = table.columns.find((column) => column.isPrimary)
  const shown = pick(table.columns, props.fieldIds)
  const rows = table.rows.map((row) =>
    row.id in pending
      ? { ...row, values: { ...row.values, [props.groupFieldId]: pending[row.id] } }
      : row,
  )
  const selected = props.select ? variables[props.select] : undefined

  const move = (rowId: string, value: string | null) => {
    if (!editable) return
    setMoved({ before: data.records, values: { ...pending, [rowId]: value } })
    writes.save([{ rowId, columnId: props.groupFieldId, value }]).catch((error) => {
      setMoved(undefined)
      notify(describeError(error), 'error')
    })
  }

  return (
    <BlockFrame
      title={props.title}
      dropped={data.dropped}
      filterIncomplete={data.filterIncomplete}
      fill
      actions={
        typeof selected === 'string' && rows.some((row) => row.id === selected) ? (
          <Button variant="quiet" onClick={() => setOpen(selected)}>
            {text.pageOpenRecord}
          </Button>
        ) : undefined
      }
    >
      {table.error ? (
        <Empty>{describeError(table.error)}</Empty>
      ) : !table.table || !groupBy ? (
        <Empty>{t.loading}</Empty>
      ) : rows.length === 0 ? (
        <Empty>
          {emptyText(text, table.table.name, props.filter, variables, table.columns, table.users)}
        </Empty>
      ) : (
        <div className="min-h-0 flex-1">
          <KanbanView
            // Not the block's own name: that is the landmark around this one.
            name={fill(text.pageRecordsOf, { name: name ?? table.table.name })}
            fields={primary ? [primary, ...shown] : shown}
            displayFields={shown}
            groupBy={{ ...groupBy, readOnly: !editable }}
            rows={rows}
            users={table.users}
            counts={new Map()}
            locked
            onMove={move}
            onOpen={(id) => (props.select ? setVariable(props.select, id) : setOpen(id))}
            renderCover={(row) =>
              props.coverFieldId ? (
                <AttachmentCover
                  path={{ tableId: props.tableId, recordId: row.id, fieldId: props.coverFieldId }}
                  value={row.values[props.coverFieldId]}
                />
              ) : null
            }
            onScroll={none}
            hasMore={more.hasMore}
            loadingMore={more.loadingMore}
            onLoadMore={more.loadMore}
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
