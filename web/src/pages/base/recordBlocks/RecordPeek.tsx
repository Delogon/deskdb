// "Open record" on a page: the record drawer of the table, over the page.
import { useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useToast } from '../../../components/Toast'
import { describe as describeError, missing } from '../../../lib/api/errors'
import { invalidateTableData } from '../../../lib/api/keys'
import { useRecord } from '../../../lib/api/queries'
import { type AttachmentCellPath, uploadFile } from '../../../lib/attachments'
import { useI18n } from '../../../lib/i18n'
import { useLinkPicker } from '../../../lib/useLinks'
import { useRecordEditing } from '../../../lib/useRecordEditing'
import { RecordDrawerPanel } from '../RecordDrawerPanel'
import { toRow, useBlockTable } from './records'

/** Writing the records of one table from a block: the normal record API. */
export function useBlockWrites(tableId: string, onWritten: () => void) {
  const { t } = useI18n()
  const queryClient = useQueryClient()
  const edits = useRecordEditing(tableId, t.gridBatchLimit)
  const refreshAttachments = async () => {
    await invalidateTableData(queryClient, tableId)
    onWritten()
  }
  return {
    edits,
    save: async (changes: Parameters<typeof edits.edit>[0]) => {
      await edits.edit(changes)
      onWritten()
    },
    refreshAttachments,
    uploadAttachments: async (path: AttachmentCellPath, files: File[]) => {
      const failures: string[] = []
      for (const file of files) {
        try {
          await uploadFile(path, file)
        } catch (error) {
          failures.push(`${file.name}: ${describeError(error)}`)
        }
      }
      await refreshAttachments()
      if (failures.length) throw new Error(failures.join('\n'))
    },
  }
}

export function useBlockPicker(tableId: string, table: ReturnType<typeof useBlockTable>) {
  const { t } = useI18n()
  const { notify } = useToast()
  return useLinkPicker({
    tableId,
    fields: table.fields,
    users: table.users,
    untitled: t.viewUntitled,
    canCreate: table.canWrite,
    onError: (error) => notify(describeError(error), 'error'),
  })
}

function Drawer({
  tableId,
  recordId,
  ids,
  onOpen,
  onWritten,
}: {
  tableId: string
  recordId: string
  ids: readonly string[]
  onOpen: (id?: string) => void
  onWritten: () => void
}) {
  const query = useRecord(tableId, recordId)
  const loaded = useMemo(() => (query.data ? [query.data] : []), [query.data])
  const table = useBlockTable(tableId, loaded)
  const writes = useBlockWrites(tableId, onWritten)
  const picker = useBlockPicker(tableId, table)
  const rows = useMemo(() => ids.map((id) => ({ id, values: {} })), [ids])
  return (
    <RecordDrawerPanel
      tableId={tableId}
      recordId={recordId}
      viewOpen
      record={query.data && !missing(query.error) ? toRow(query.data) : undefined}
      error={query.error}
      columns={table.columns}
      hiddenFields={new Set()}
      users={table.users}
      commentId={undefined}
      canWrite={table.canWrite}
      canComment={table.canComment}
      rows={rows}
      paging={{
        hasNextPage: false,
        isFetchingNextPage: false,
        fetchNextPage: async () => ({ isFetchNextPageError: false, error: null }),
      }}
      openRecord={onOpen}
      save={writes.save}
      uploadAttachments={writes.uploadAttachments}
      refreshAttachments={writes.refreshAttachments}
      searchLinkRecords={picker.search}
      createLinkRecord={picker.create}
    />
  )
}

/** The record drawer, when there is a record to show. */
export function RecordPeek({
  recordId,
  ...props
}: Omit<Parameters<typeof Drawer>[0], 'recordId'> & { recordId: string | undefined }) {
  return recordId ? <Drawer recordId={recordId} {...props} /> : null
}
