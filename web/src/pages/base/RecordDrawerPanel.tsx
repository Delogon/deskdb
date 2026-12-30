import type {
  GridCellEdit,
  GridColumn,
  GridRow,
  GridUser,
  LinkRecord,
  LinkRecordPage,
} from '@deskdb/grid'
import { useRouter } from '@tanstack/react-router'
import type { ComponentProps } from 'react'
import { AttachmentField } from '../../components/AttachmentField'
import { LinkField } from '../../components/LinkField'
import { RecordComments } from '../../components/RecordComments'
import { RecordDrawer } from '../../components/RecordDrawer'
import { RecordHistory } from '../../components/RecordHistory'
import { ReferenceField } from '../../components/ReferenceField'
import { useToast } from '../../components/Toast'
import { describe as describeError } from '../../lib/api/errors'
import type { AttachmentCellPath } from '../../lib/attachments'
import { useGridLabels } from '../../lib/gridLabels'

/**
 * The editor of a field that the plain inputs cannot edit: attachments, links
 * and references. Null for every other field. The drawer and the record block
 * of a page use it.
 */
export function fieldEditor({
  field,
  value,
  path,
  labels,
  canWrite,
  save,
  uploadAttachments,
  refreshAttachments,
  searchLinkRecords,
  createLinkRecord,
}: {
  field: GridColumn
  value: unknown
  path: AttachmentCellPath
  labels: ComponentProps<typeof LinkField>['labels']
  canWrite: boolean
  save: (edits: GridCellEdit[]) => Promise<void>
  uploadAttachments: (path: AttachmentCellPath, files: File[]) => Promise<void>
  refreshAttachments: (path: AttachmentCellPath) => Promise<void>
  searchLinkRecords: (columnId: string, query: string) => Promise<LinkRecordPage>
  createLinkRecord?: (columnId: string, text: string) => Promise<LinkRecord | null>
}) {
  const rowId = path.recordId
  if (field.type === 'attachment') {
    return (
      <AttachmentField
        name={field.name}
        path={path}
        value={value}
        onUpload={(files) => uploadAttachments(path, files)}
        onChanged={() => void refreshAttachments(path)}
        readOnly={!canWrite}
      />
    )
  }
  // Without write access a link shows as text, like any read-only field.
  if (field.type === 'link' && field.link && canWrite) {
    return (
      <LinkField
        field={field}
        recordId={rowId}
        value={value}
        labels={labels}
        searchLinkRecords={searchLinkRecords}
        createLinkRecord={createLinkRecord}
        onSave={(ids) => save([{ rowId, columnId: field.id, value: ids }])}
      />
    )
  }
  // A reference names one record of another table.
  if (field.type === 'reference' && canWrite) {
    return (
      <ReferenceField
        field={field}
        value={value}
        onSave={(id) => save([{ rowId, columnId: field.id, value: id }])}
      />
    )
  }
  return null
}

/** The record open beside the table: its fields, comments and history, and paging to its neighbours. */
export function RecordDrawerPanel({
  tableId,
  recordId,
  viewOpen,
  record,
  error,
  columns,
  hiddenFields,
  users,
  commentId,
  canWrite,
  canComment,
  rows,
  paging,
  openRecord,
  save,
  uploadAttachments,
  refreshAttachments,
  searchLinkRecords,
  createLinkRecord,
}: {
  tableId: string | undefined
  recordId: string | undefined
  /** A view is open; the drawer shows only on top of one. */
  viewOpen: boolean
  record: GridRow | undefined
  error: unknown
  columns: GridColumn[]
  hiddenFields: ReadonlySet<string>
  users: readonly GridUser[] | undefined
  commentId: string | undefined
  canWrite: boolean
  canComment: boolean
  /** The loaded records, the drawer's neighbours. */
  rows: readonly GridRow[]
  paging: {
    hasNextPage: boolean
    isFetchingNextPage: boolean
    fetchNextPage: () => Promise<{
      isFetchNextPageError: boolean
      error: unknown
      data?: { pages: { records?: { id: string }[] | null }[] }
    }>
  }
  openRecord: (id?: string) => void
  save: (edits: GridCellEdit[]) => Promise<void>
  uploadAttachments: (path: AttachmentCellPath, files: File[]) => Promise<void>
  refreshAttachments: (path: AttachmentCellPath) => Promise<void>
  searchLinkRecords: (columnId: string, query: string) => Promise<LinkRecordPage>
  createLinkRecord?: (columnId: string, text: string) => Promise<LinkRecord | null>
}) {
  const router = useRouter()
  const { notify } = useToast()
  const labels = useGridLabels()
  const recordIndex = recordId ? rows.findIndex(({ id }) => id === recordId) : -1

  const openNext = async () => {
    const next = rows[recordIndex + 1]
    if (next) {
      openRecord(next.id)
      return
    }
    const href = router.state.location.href
    const result = await paging.fetchNextPage()
    if (router.state.location.href !== href) return
    if (result.isFetchNextPageError) {
      notify(describeError(result.error), 'error')
      return
    }
    const loaded = result.data?.pages.flatMap((page) => page.records ?? []) ?? []
    const index = loaded.findIndex(({ id }) => id === recordId)
    if (index >= 0 && loaded[index + 1]) openRecord(loaded[index + 1]?.id)
  }

  return (
    <RecordDrawer
      open={Boolean(recordId && viewOpen)}
      record={record}
      fields={columns}
      hiddenFields={hiddenFields}
      users={users}
      error={error ? describeError(error) : undefined}
      activity={
        tableId && recordId ? (
          <>
            <RecordComments
              tableId={tableId}
              recordId={recordId}
              canComment={canComment}
              focusId={commentId}
            />
            <RecordHistory tableId={tableId} recordId={recordId} fields={columns} users={users} />
          </>
        ) : undefined
      }
      tableId={tableId}
      onOpenRecord={(id) => openRecord(id)}
      onClose={() => openRecord()}
      onPrevious={recordIndex > 0 ? () => openRecord(rows[recordIndex - 1]?.id) : undefined}
      onNext={
        recordIndex >= 0 &&
        (rows[recordIndex + 1] || (paging.hasNextPage && !paging.isFetchingNextPage))
          ? () => void openNext()
          : undefined
      }
      renderField={({ field, value }) =>
        tableId && recordId
          ? fieldEditor({
              field,
              value,
              path: { tableId, recordId, fieldId: field.id },
              labels: labels.link,
              canWrite,
              save,
              uploadAttachments,
              refreshAttachments,
              searchLinkRecords,
              createLinkRecord,
            })
          : null
      }
      onSave={(columnId, value) =>
        recordId ? save([{ rowId: recordId, columnId, value }]) : Promise.resolve()
      }
    />
  )
}
