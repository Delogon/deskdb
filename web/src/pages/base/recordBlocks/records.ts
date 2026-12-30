// What the blocks that show records share: the table as the viewer sees it,
// the records of a block with its further pages, and writing them.
import type { GridColumn, GridRow, GridUser } from '@deskdb/grid'
import { useInfiniteQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import type { Filter } from '../../../lib/api/generated'
import { type BlockResult, pageKeys, postPageData } from '../../../lib/api/pages'
import {
  type Record as ApiRecord,
  type Field,
  useBase,
  useTable,
  useWorkspaceMembers,
} from '../../../lib/api/queries'
import { toGridColumn } from '../../../lib/fieldTypes'
import { useI18n } from '../../../lib/i18n'
import { linkOptionsOf } from '../../../lib/links'
import { usePermissionsIn } from '../../../lib/permissions'
import { showMasks } from '../../../lib/personalMask'
import { useLinkedTablesRealtime, useTableRealtime } from '../../../lib/realtime-context'
import { useLinkLabels } from '../../../lib/useLinks'
import { useBlockPage } from '../blocks/context'
import type { VariableValues } from '../blocks/types'

/** The answer of a block that shows records, as the server writes it. */
export interface RecordsResult {
  tableId: string
  fieldIds?: string[]
  records?: ApiRecord[]
  next?: string
  viewId?: string
  name?: string
  kind?: string
  /** A view that reads its own records: the block's filter with its values. */
  filter?: Filter
  dropped?: unknown[]
  filterIncomplete?: boolean
}

export const recordsResult = (result: BlockResult | undefined) => result as unknown as RecordsResult

export const toRow = (record: ApiRecord): GridRow => ({
  id: record.id,
  values: showMasks(record.values ?? {}),
  rowColor: record.rowColor,
  cellColors: record.cellColors,
  evaluationErrors: record.errors,
})

/**
 * The records of a block. The page's data brings the first page; more is read
 * for this block alone, and again when the block is.
 */
export function useBlockRecords(blockId: string, result: RecordsResult, variables: VariableValues) {
  const { pageId, declared } = useBlockPage()
  // Unset is sent as null, or the server would fill in the default.
  const sent = Object.fromEntries(declared.map(({ name }) => [name, variables[name] ?? null]))
  const { next } = result
  const key = `${next}|${JSON.stringify(sent)}`
  const [wanted, setWanted] = useState<string>()
  const active = wanted === key && next !== undefined
  const more = useInfiniteQuery({
    queryKey: [...pageKeys.more(pageId), blockId, sent, next],
    queryFn: async ({ pageParam }) => {
      const answer = await postPageData(pageId, {
        variables: sent,
        blocks: [blockId],
        cursors: { [blockId]: pageParam },
      })
      const block = answer.blocks[blockId]
      if (!block?.ok) throw new Error(block?.code ?? 'error')
      return recordsResult(block)
    },
    initialPageParam: next ?? '',
    getNextPageParam: (last) => last.next,
    enabled: active,
  })

  const extra = active ? more.data : undefined
  const records = useMemo(() => {
    const all = [result.records ?? [], ...(extra?.pages ?? []).map((page) => page.records ?? [])]
    // A record that moved between two reads is shown once.
    return [...new Map(all.flat().map((record) => [record.id, record])).values()]
  }, [result.records, extra])
  return {
    records,
    hasMore: next !== undefined && (!extra || Boolean(more.hasNextPage)),
    loadingMore: active && more.isFetching,
    loadMore: () => {
      if (!active) setWanted(key)
      else if (more.isError && !more.data) void more.refetch()
      else void more.fetchNextPage({ cancelRefetch: false })
    },
  }
}

/**
 * A table as the viewer sees it, with its records as the grid and the views
 * read them. It follows the table, so that names, fields and links stay true.
 */
export function useBlockTable(tableId: string, records: readonly ApiRecord[]) {
  const { t } = useI18n()
  const { baseId } = useBlockPage()
  const base = useBase(baseId)
  const workspaceId = base.data?.workspaceId
  const permissions = usePermissionsIn(workspaceId, base.data)
  const canWrite = permissions.can('records.write')
  const members = useWorkspaceMembers(workspaceId).data ?? undefined
  const users: readonly GridUser[] | undefined = members
  const table = useTable(tableId)
  const fields: readonly Field[] = table.data?.fields ?? []
  useTableRealtime(tableId)
  useLinkedTablesRealtime(
    fields.flatMap((field) => linkOptionsOf(field)?.targetTableId ?? []).sort(),
  )
  const linkLabels = useLinkLabels({
    tableId,
    fields,
    records,
    untitled: t.viewUntitled,
    users,
  })
  const columns = useMemo<GridColumn[]>(
    () =>
      (table.data?.fields ?? []).map((field) =>
        toGridColumn(field, {
          readOnly:
            field.readOnly ||
            field.access === 'read_only' ||
            (field.personalAccess !== undefined && field.personalAccess !== 'clear') ||
            !canWrite,
          linkLabels: linkLabels[field.id],
        }),
      ),
    [table.data?.fields, canWrite, linkLabels],
  )
  const rows = useMemo(() => records.map(toRow), [records])
  return {
    table: table.data,
    pending: table.isPending,
    error: table.error,
    fields,
    columns,
    rows,
    users,
    canWrite,
    canComment: permissions.can('comments.write'),
  }
}

export type BlockTable = ReturnType<typeof useBlockTable>

/** The columns with these ids, in this order; what the viewer does not see is left out. */
export function pick(columns: readonly GridColumn[], ids: readonly string[] | undefined) {
  const byId = new Map(columns.map((column) => [column.id, column]))
  return (ids ?? []).flatMap((id) => byId.get(id) ?? [])
}
