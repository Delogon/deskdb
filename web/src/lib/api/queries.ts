// Server state in the page: what is fetched, and when it is fetched again.
import {
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query'
import type { InfiniteData } from '@tanstack/react-query'
import { unwrap } from './errors'
import { ApiError } from './errors'
import {
  createBase,
  createField,
  createRecords,
  createTable,
  getSession,
  getTable,
  listBases,
  listTables,
  queryRecords,
  signIn,
  signOut,
  trashField,
  updateField,
  updateRecords,
} from './generated'
import type {
  Base,
  Field,
  Record,
  RecordsPage,
  RecordsQuery,
  SessionInfo,
  Table,
  TableSummary,
  UpdateFieldInputBody,
  View,
} from './generated'

export type {
  Base,
  Field,
  Record,
  RecordsQuery,
  SessionInfo,
  Table,
  TableSummary,
  UpdateFieldInputBody,
  View,
}

/** Every query has a key, so that a change can fetch again exactly what it concerns. */
export const keys = {
  session: ['session'] as const,
  bases: (workspaceId: string) => ['bases', workspaceId] as const,
  tables: (baseId: string) => ['tables', baseId] as const,
  table: (tableId: string) => ['table', tableId] as const,
  records: (tableId: string) => ['records', tableId] as const,
}

async function fetchSession(): Promise<SessionInfo | null> {
  try {
    return await unwrap(getSession())
  } catch (error) {
    // Nobody signed in is a state, not an error.
    if (error instanceof ApiError && error.unauthorized) {
      return null
    }
    throw error
  }
}

export const sessionOptions = queryOptions({
  queryKey: keys.session,
  queryFn: fetchSession,
  staleTime: 60_000,
  retry: false,
})

/** Who is signed in, and the workspaces they belong to. */
export function useSession() {
  const session = useQuery(sessionOptions)
  return { session: session.data ?? null, loading: session.isPending, error: session.error }
}

/** Puts a session in the page without asking the server, right after it was opened. */
export function adoptSession(queryClient: QueryClient, session: SessionInfo) {
  queryClient.setQueryData(keys.session, session)
}

export function useBases(workspaceId: string | undefined) {
  return useQuery({
    queryKey: keys.bases(workspaceId ?? ''),
    queryFn: async () => unwrap(listBases({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined,
  })
}

export function useTables(baseId: string | undefined) {
  return useQuery({
    queryKey: keys.tables(baseId ?? ''),
    queryFn: async () => unwrap(listTables({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined,
  })
}

export function tableOptions(tableId: string) {
  return queryOptions({
    queryKey: keys.table(tableId),
    queryFn: async () => unwrap(getTable({ path: { tableId } })),
  })
}

export function useTable(tableId: string | undefined) {
  return useQuery({ ...tableOptions(tableId ?? ''), enabled: tableId !== undefined })
}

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

export function useSignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { email: string; password: string }) =>
      unwrap(signIn({ body: input })),
    onSuccess: (session) => adoptSession(queryClient, session),
  })
}

/** Signs out: on the server, and then everything remembered in the page. */
export function useSignOut() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => signOut(),
    onSettled: () => queryClient.clear(),
  })
}

export function useCreateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string }) =>
      unwrap(createBase({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) => queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) }),
  })
}

export function useCreateTable(baseId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string }) =>
      unwrap(createTable({ path: { baseId: baseId ?? '' }, body: input })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.tables(baseId ?? '') }),
  })
}

export function useCreateField(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string; type: string; options?: unknown }) =>
      unwrap(createField({ path: { tableId }, body: input })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useChangeField(tableId: string) {
  const queryClient = useQueryClient()
  const again = () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
  const change = useMutation({
    mutationFn: async (input: { fieldId: string } & UpdateFieldInputBody) => {
      const { fieldId, ...changes } = input
      return unwrap(updateField({ path: { fieldId }, body: changes }))
    },
    onSuccess: again,
  })
  const remove = useMutation({
    mutationFn: async (fieldId: string) => trashField({ path: { fieldId } }),
    onSuccess: again,
  })
  return { change, remove }
}

export function useCreateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (records: { values: Record['values'] }[]) =>
      unwrap(createRecords({ path: { tableId }, body: { records } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.records(tableId) }),
  })
}

/**
 * Changes values of records. The page shows the change at once. If the server
 * refuses it, the old values come back and the error is thrown to the caller.
 */
export function useUpdateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (patches: { id: string; values: Record['values'] }[]) =>
      unwrap(
        updateRecords({
          path: { tableId },
          body: { records: patches.map(({ id, values }) => ({ id, values })) },
        }),
      ),
    onMutate: async (patches) => {
      await queryClient.cancelQueries({ queryKey: keys.records(tableId) })
      const before = snapshot(queryClient, tableId)
      for (const { id, values } of patches) {
        queryClient.setQueriesData<Pages>({ queryKey: keys.records(tableId) }, (data) =>
          data &&
          mapRecords(data, (record) =>
            record.id === id ? { ...record, values: { ...record.values, ...values } } : record,
          ),
        )
      }
      return { before }
    },
    onError: (_error, _patches, context) => {
      if (context) {
        restore(queryClient, context.before)
      }
    },
    onSuccess: (stored) => {
      // What the server stored is the truth: it fills in fields that are set
      // by the server, such as the time of the last change.
      const truth = new Map((stored ?? []).map((record) => [record.id, record]))
      queryClient.setQueriesData<Pages>({ queryKey: keys.records(tableId) }, (data) =>
        data && mapRecords(data, (record) => truth.get(record.id) ?? record),
      )
    },
  })
}

function mapRecords(data: Pages, change: (record: Record) => Record): Pages {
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
