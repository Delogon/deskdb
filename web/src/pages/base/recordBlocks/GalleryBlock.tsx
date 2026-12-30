import { useState } from 'react'
import { AttachmentCover } from '../../../components/AttachmentField'
import { GalleryView } from '../../../components/RecordCollectionViews'
import { Button } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from '../blocks/types'
import { BlockFrame, Empty, LoadMore } from './BlockFrame'
import { emptyText } from './emptyText'
import { wrapCards } from './narrow'
import { RecordPeek } from './RecordPeek'
import { pick, recordsResult, useBlockRecords, useBlockTable } from './records'

const none = () => {}

export default function GalleryBlock({
  block,
  name,
  props,
  result,
  variables,
  setVariable,
  refresh,
}: BlockComponentProps<'gallery'>) {
  const { t } = useI18n()
  const text = usePageText()
  const data = recordsResult(result)
  const more = useBlockRecords(block.id, data, variables)
  const table = useBlockTable(props.tableId, more.records)
  const [open, setOpen] = useState<string>()

  const named = table.columns.find(({ id }) => id === props.titleFieldId)
  const title = named ?? table.columns.find((column) => column.isPrimary)
  const image = props.imageFieldId
  const selected = props.select ? variables[props.select] : undefined
  const rows = table.rows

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
      ) : !table.table ? (
        <Empty>{t.loading}</Empty>
      ) : rows.length === 0 ? (
        <Empty>
          {emptyText(text, table.table.name, props.filter, variables, table.columns, table.users)}
        </Empty>
      ) : (
        <div className={`min-h-0 flex-1 ${wrapCards}`}>
          <GalleryView
            bare
            // Not the block's own name: that is the landmark around this one.
            name={fill(text.pageRecordsOf, { name: name ?? table.table.name })}
            primary={title}
            fields={pick(table.columns, props.fieldIds)}
            rows={rows}
            users={table.users}
            fit={props.fit ?? 'cover'}
            locked
            attachmentFields={[]}
            renderCover={
              image && data.fieldIds?.includes(image)
                ? (row, fit) => (
                    <AttachmentCover
                      path={{ tableId: props.tableId, recordId: row.id, fieldId: image }}
                      value={row.values[image]}
                      fit={fit}
                    />
                  )
                : undefined
            }
            onOpen={(id) => (props.select ? setVariable(props.select, id) : setOpen(id))}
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
