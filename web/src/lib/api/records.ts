import {
  type InfiniteData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type Record as ApiRecord,
  createRecords,
  deleteRecords,
  getRecord,
  listRecordHistory,
  queryRecordGroups,
  queryRecordSummaries,
  queryRecords,
  type RecordGroupsQuery,
  type RecordSummariesQuery,
  type RecordsPage,
  type RecordsQuery,
  restoreTrashedRecords,
  updateRecords,
} from './generated'
import { invalidateTableData, keys } from './keys'

type Pages = InfiniteData<RecordsPage, string>

/** The records of a table, a page at a time. The grid asks for more as it scrolls. */
export function useRecords(tableId: string | undefined, query: RecordsQuery) {
  return useInfiniteQuery({
    queryKey: [...keys.records(tableId ?? ''), query],
    queryFn: ({ pageParam }) =>
      unwrap(
        queryRecords({
          path: { tableId: tableId ?? '' },
          body: { ...query, cursor: pageParam || undefined },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: tableId !== undefined,
  })
}

export function useRecordGroups(tableId: string | undefined, query: RecordGroupsQuery) {
  const result = useQuery({
    queryKey: [...keys.groups(tableId ?? ''), query],
    queryFn: () => unwrap(queryRecordGroups({ path: { tableId: tableId ?? '' }, body: query })),
    enabled: tableId !== undefined && Boolean(query.groupFields?.length),
  })
  // M7-D08: a large table lists the first groups of each level and says it did.
  return {
    ...result,
    groups: result.data?.groups,
    truncated: result.data?.truncated ?? false,
    groupLimit: result.data?.limit ?? 0,
  }
}

export const recordOptions = (tableId: string, recordId: string) =>
  queryOptions({
    queryKey: keys.record(tableId, recordId),
    queryFn: () => unwrap(getRecord({ path: { tableId, recordId } })),
    retry: false,
  })

export function useRecord(tableId: string | undefined, recordId: string | undefined) {
  return useQuery({
    ...recordOptions(tableId ?? '', recordId ?? ''),
    enabled: Boolean(tableId && recordId),
  })
}

/**
 * A record's history, newest first, a page at a time. Its key sits under the
 * record's, so every change to the table's records fetches it again: the
 * drawer follows edits made anywhere, live.
 */
export function useRecordHistory(tableId: string | undefined, recordId: string | undefined) {
  return useInfiniteQuery({
    queryKey: [...keys.record(tableId ?? '', recordId ?? ''), 'history'],
    queryFn: ({ pageParam }) =>
      unwrap(
        listRecordHistory({
          path: { tableId: tableId ?? '', recordId: recordId ?? '' },
          query: { cursor: pageParam || undefined },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: Boolean(tableId && recordId),
  })
}

export function useRecordSummaries(tableId: string | undefined, query: RecordSummariesQuery) {
  return useQuery({
    queryKey: [...keys.summaries(tableId ?? ''), query],
    queryFn: () => unwrap(queryRecordSummaries({ path: { tableId: tableId ?? '' }, body: query })),
    enabled: tableId !== undefined && Boolean(query.columns?.length),
  })
}

export function useCreateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: { records: { values: ApiRecord['values'] }[]; formViewId?: string }) =>
      writtenRecords(await unwrap(createRecords({ path: { tableId }, body }))),
    onSuccess: () => {
      return invalidateTableData(queryClient, tableId)
    },
  })
}

export function useDeleteRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) =>
      deletedRecords(await unwrap(deleteRecords({ path: { tableId }, body: { ids } }))),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['trash'] })
      return invalidateTableData(queryClient, tableId)
    },
  })
}

export function useRestoreRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (trashIds: string[]) =>
      unwrap(restoreTrashedRecords({ path: { tableId }, body: { trashIds } })),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['trash'] })
      return invalidateTableData(queryClient, tableId)
    },
  })
}

// M6-A02: a write answers with the records, or with what it would do when it
// is a dry run. The page never asks for a dry run, so the second is empty here.
export function writtenRecords(answer: ApiRecord[] | null | object): ApiRecord[] {
  return Array.isArray(answer) ? answer : []
}

function deletedRecords(answer: object): { deleted: number; trashIds: string[] } {
  const done = answer as { deleted?: number; trashIds?: string[] | null }
  return { deleted: done.deleted ?? 0, trashIds: done.trashIds ?? [] }
}

/**
 * Changes values of records. The page shows the change at once. If the server
 * refuses it, the old values come back and the error is thrown to the caller.
 */
export function useUpdateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (patches: { id: string; values: ApiRecord['values'] }[]) =>
      writtenRecords(
        await unwrap(
          updateRecords({
            path: { tableId },
            body: { records: patches.map(({ id, values }) => ({ id, values })) },
          }),
        ),
      ),
    onMutate: async (patches) => {
      await Promise.all([
        queryClient.cancelQueries({ queryKey: keys.records(tableId) }),
        ...patches.map(({ id }) =>
          queryClient.cancelQueries({ queryKey: keys.record(tableId, id) }),
        ),
      ])
      const before = snapshot(queryClient, tableId)
      const details = new Map<string, ApiRecord>()
      const byId = new Map(patches.map(({ id, values }) => [id, values]))
      queryClient.setQueriesData<Pages>(
        { queryKey: keys.records(tableId) },
        (data) =>
          data &&
          mapRecords(data, (record) => {
            const values = byId.get(record.id)
            return values ? { ...record, values: { ...record.values, ...values } } : record
          }),
      )
      for (const { id, values } of patches) {
        const key = keys.record(tableId, id)
        queryClient.setQueryData<ApiRecord>(key, (record) => {
          if (!record) return undefined
          details.set(id, record)
          return { ...record, values: { ...record.values, ...values } }
        })
      }
      return { before, details }
    },
    onError: (_error, _patches, context) => {
      if (context) {
        restore(queryClient, context.before)
        for (const [id, record] of context.details) {
          queryClient.setQueryData(keys.record(tableId, id), record)
        }
      }
      void invalidateTableData(queryClient, tableId)
    },
    onSuccess: (stored) => {
      // What the server stored is the truth: it fills in fields that are set
      // by the server, such as the time of the last change.
      const truth = new Map((stored ?? []).map((record) => [record.id, record]))
      for (const [id, record] of truth) {
        queryClient.setQueryData<ApiRecord>(keys.record(tableId, id), (detail) => detail && record)
      }
      queryClient.setQueriesData<Pages>(
        { queryKey: keys.records(tableId) },
        (data) => data && mapRecords(data, (record) => truth.get(record.id) ?? record),
      )
      // A write may have changed a group, a summary, a claim or, in a self-link, a label.
      void invalidateTableData(queryClient, tableId)
    },
  })
}

function mapRecords(data: Pages, change: (record: ApiRecord) => ApiRecord): Pages {
  return {
    ...data,
    pages: data.pages.map((page) => ({
      ...page,
      // A table without records comes back with none at all, not an empty list.
      records: (page.records ?? []).map(change),
    })),
  }
}

function snapshot(queryClient: QueryClient, tableId: string) {
  const entries: [unknown, Pages | undefined][] = []
  for (const query of queryClient.getQueryCache().findAll({ queryKey: keys.records(tableId) })) {
    entries.push([query.queryKey, query.state.data as Pages | undefined])
  }
  return entries
}

function restore(queryClient: QueryClient, before: [unknown, Pages | undefined][]) {
  for (const [queryKey, data] of before) {
    queryClient.setQueryData(queryKey as readonly unknown[], data)
  }
}
