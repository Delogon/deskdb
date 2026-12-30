import { formatClipboardCell, type GridColumn, type GridRow } from '@deskdb/grid'
import { useState } from 'react'
import { AttachmentField } from '../../../components/AttachmentField'
import { FieldValue, isEmptyValue } from '../../../components/FieldValue'
import { DrawerField } from '../../../components/RecordDrawer'
import { Button } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import { useGridLabels } from '../../../lib/gridLabels'
import { useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from '../blocks/types'
import { fieldEditor } from '../RecordDrawerPanel'
import { BlockFrame, Empty } from './BlockFrame'
import { Pictures } from './Pictures'
import { RecordPeek, useBlockPicker, useBlockWrites } from './RecordPeek'
import { pick, recordsResult, useBlockTable } from './records'

const none: never[] = []

export default function RecordBlock({ props, result, refresh }: BlockComponentProps<'record'>) {
  const { t } = useI18n()
  const text = usePageText()
  const labels = useGridLabels()
  const data = recordsResult(result)
  const table = useBlockTable(props.tableId, data.records ?? none)
  const writes = useBlockWrites(props.tableId, refresh)
  const picker = useBlockPicker(props.tableId, table)
  const [open, setOpen] = useState<string>()

  const row = table.rows[0]
  const primary = table.columns.find((column) => column.isPrimary)
  const title =
    row && primary
      ? formatClipboardCell(row.values[primary.id], primary, table.users).trim()
      : undefined
  const image = data.fieldIds?.includes(props.imageFieldId ?? '') ? props.imageFieldId : undefined
  const editable = props.editable === true && table.canWrite
  const fields = pick(
    table.columns,
    props.fieldIds?.filter((id) => data.fieldIds?.includes(id)),
  ).filter(
    (field) =>
      // The title and the pictures stand above already, unless they are edited.
      (editable || (field.id !== primary?.id && field.id !== image)) &&
      !(props.hideEmpty && isEmptyValue(row?.values[field.id])),
  )
  // A block that shows one thing does not name it twice: the name of the record
  // alone needs no heading above it, and one long text needs no label below the
  // heading.
  const only = fields.length === 1 ? fields[0] : undefined
  const headed = !(only && only.id === primary?.id)
  const unlabelled = !editable && only?.type === 'longText'
  const side = props.layout === 'side' && image !== undefined
  const columns = props.columns === 2 ? 'sm:grid-cols-2' : ''

  const editor = (field: GridColumn, record: GridRow) => {
    const value = record.values[field.id]
    const path = { tableId: props.tableId, recordId: record.id, fieldId: field.id }
    return (
      fieldEditor({
        field,
        value,
        path,
        labels: labels.link,
        canWrite: !field.readOnly,
        save: writes.save,
        uploadAttachments: writes.uploadAttachments,
        refreshAttachments: writes.refreshAttachments,
        searchLinkRecords: picker.search,
        createLinkRecord: picker.create,
      }) ?? (
        <DrawerField
          field={field}
          value={value}
          users={table.users}
          evaluationError={record.evaluationErrors?.[field.id]?.message}
          onSave={(next) => writes.save([{ rowId: record.id, columnId: field.id, value: next }])}
        />
      )
    )
  }

  const view = (field: GridColumn, record: GridRow) => {
    if (isEmptyValue(record.values[field.id])) {
      return <span className="text-[var(--db-text-muted)]">—</span>
    }
    if (field.type === 'attachment') {
      return (
        <AttachmentField
          name={field.name}
          path={{ tableId: props.tableId, recordId: record.id, fieldId: field.id }}
          value={record.values[field.id]}
          onUpload={async () => {}}
          onChanged={refresh}
          readOnly
        />
      )
    }
    return (
      // Chips of several options or links wrap here instead of being cut off.
      <div className="min-w-0 break-words [&_div]:flex-wrap [&_span]:text-left">
        <FieldValue column={field} row={record} users={table.users} wrapText />
      </div>
    )
  }

  const openButton = row ? (
    <Button variant="quiet" onClick={() => setOpen(row.id)}>
      {text.pageOpenRecord}
    </Button>
  ) : undefined

  return (
    // Without a title the button stands beside the record's name, not in a bar of its own.
    <BlockFrame
      title={props.title}
      dropped={data.dropped}
      actions={props.title ? openButton : undefined}
    >
      {table.error ? (
        <Empty>{describeError(table.error)}</Empty>
      ) : (data.records ?? none).length === 0 ? (
        <Empty>{text.pageNoRecordChosen}</Empty>
      ) : !table.table || !row ? (
        <Empty>{t.loading}</Empty>
      ) : (
        <div
          key={row.id}
          className={`grid min-w-0 items-start gap-4 p-4 ${
            side ? 'md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]' : ''
          }`}
        >
          {image ? (
            <Pictures
              path={{ tableId: props.tableId, recordId: row.id, fieldId: image }}
              value={row.values[image]}
            />
          ) : null}
          <div className="min-w-0 space-y-4">
            <div className="flex flex-wrap items-start justify-between gap-2">
              {headed ? (
                <h3 className="min-w-0 break-words text-xl font-semibold">
                  {title || t.viewUntitled}
                </h3>
              ) : null}
              {props.title ? null : openButton}
            </div>
            {editable ? (
              <div className={`grid min-w-0 items-start gap-4 ${columns}`}>
                {fields.map((field) => (
                  <div key={field.id} className="min-w-0">
                    {editor(field, row)}
                  </div>
                ))}
              </div>
            ) : (
              <dl className={`grid min-w-0 items-start gap-x-6 gap-y-3 ${columns}`}>
                {fields.map((field) => (
                  <div key={field.id} className="min-w-0 space-y-0.5 text-sm">
                    {/* An attachment names itself. */}
                    <dt
                      className={
                        unlabelled ||
                        (field.type === 'attachment' && !isEmptyValue(row.values[field.id]))
                          ? 'sr-only'
                          : 'text-xs font-medium text-[var(--db-text-muted)]'
                      }
                    >
                      {field.name}
                    </dt>
                    <dd className="min-w-0">{view(field, row)}</dd>
                  </div>
                ))}
              </dl>
            )}
          </div>
        </div>
      )}
      <RecordPeek
        tableId={props.tableId}
        recordId={open}
        ids={row ? [row.id] : none}
        onOpen={setOpen}
        onWritten={refresh}
      />
    </BlockFrame>
  )
}
