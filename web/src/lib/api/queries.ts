// Server state in the page: what is fetched, and when it is fetched again.
import {
  type InfiniteData,
  type QueryClient,
  queryOptions,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { linkClaims, mergeClaims } from '../links'
import { downloadTemplate } from '../transfer'
import { useDebouncedValue } from '../useDebouncedValue'
import { ApiError, unwrap } from './errors'
import {
  type Record as ApiRecord,
  type ApiToken,
  type ApiTokenCreate,
  addSelectOption,
  type Base,
  type BaseOverview,
  type BasePermissions,
  type BaseRoleRequest,
  cancelFieldConversion,
  confirmFieldConversion,
  createApiToken,
  createBase,
  createField,
  createRecords,
  createTable,
  createView,
  deleteRecords,
  duplicateField,
  duplicateTable,
  duplicateView,
  type Field,
  getBase,
  getBaseOverview,
  getBasePermissions,
  getFieldImpact,
  getRecord,
  getSession,
  getSetupStatus,
  getTable,
  getTableImpact,
  type Impact,
  type ImportBaseRequest,
  importBaseTemplate,
  leaveWorkspace,
  listApiTokens,
  listBases,
  listRecordHistory,
  listTables,
  listTrash,
  listWorkspaceMembers,
  mergeSelectOptions,
  type NewTableStorage,
  type PreviewFieldConversionInputBody,
  previewFieldConversion,
  purgeFromTrash,
  queryRecordGroups,
  queryRecordSummaries,
  queryRecords,
  type RecordGroupsQuery,
  type RecordSummariesQuery,
  type RecordsPage,
  type RecordsQuery,
  removeWorkspaceMember,
  renameTable,
  reorderFields,
  reorderTables,
  reorderViews,
  restoreFromTrash,
  restoreTrashedRecords,
  revokeApiToken,
  type SearchPage,
  type SearchResult,
  type SearchSkipped,
  type SessionInfo,
  searchBase,
  setBaseRole,
  setTablePermissions,
  setup,
  signIn,
  signOut,
  type Table,
  type TableAccessRequest,
  type TableOverview,
  type TableSummary,
  type Template,
  type TrashItem,
  trashBase,
  trashField,
  trashTable,
  trashView,
  type UpdateFieldInputBody,
  updateBase,
  updateField,
  updateRecords,
  updateView,
  updateWorkspaceMember,
  type View,
  type WorkspaceMember,
} from './generated'

export type {
  ApiRecord as Record,
  ApiToken,
  ApiTokenCreate,
  Base,
  BaseOverview,
  BasePermissions,
  Field,
  Impact,
  ImportBaseRequest,
  NewTableStorage,
  RecordsQuery,
  SearchResult,
  SessionInfo,
  Table,
  TableOverview,
  TableSummary,
  Template,
  TrashItem,
  UpdateFieldInputBody,
  View,
  WorkspaceMember,
}

/** Every query has a key, so that a change can fetch again exactly what it concerns. */
export const keys = {
  setup: ['setup'] as const,
  session: ['session'] as const,
  members: (workspaceId: string) => ['members', workspaceId] as const,
  tokens: ['api-tokens'] as const,
  bases: (workspaceId: string) => ['bases', workspaceId] as const,
  tables: (baseId: string) => ['tables', baseId] as const,
  overview: (baseId: string) => ['overview', baseId] as const,
  table: (tableId: string) => ['table', tableId] as const,
  records: (tableId: string) => ['records', tableId] as const,
  recordDetails: (tableId: string) => ['record-details', tableId] as const,
  record: (tableId: string, recordId: string) =>
    [...keys.recordDetails(tableId), recordId] as const,
  groups: (tableId: string) => ['record-groups', tableId] as const,
  summaries: (tableId: string) => ['record-summaries', tableId] as const,
  fieldImpact: (fieldId: string) => ['field-impact', fieldId] as const,
  tableImpact: (tableId: string) => ['table-impact', tableId] as const,
  search: (baseId: string) => ['search', baseId] as const,
  permissions: (baseId: string) => ['permissions', baseId] as const,
  trash: (workspaceId: string) => ['trash', workspaceId] as const,
  /** What the record picker needs about a table's records; refetched with its records. */
  links: (tableId: string) => ['links', tableId] as const,
  linkKnown: (tableId: string) => ['links', tableId, 'known'] as const,
  linkClaims: (tableId: string, fieldId: string) => ['links', tableId, 'claims', fieldId] as const,
}

export const setupStatusOptions = queryOptions({
  queryKey: keys.setup,
  queryFn: async () => unwrap(getSetupStatus()),
  staleTime: 30_000,
  retry: false,
})

export function useSetupStatus() {
  return useQuery(setupStatusOptions)
}

export function useCompleteSetup() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      token: string
      email: string
      name: string
      password: string
      workspaceName?: string
    }) => unwrap(setup({ body: input })),
    onSuccess: (session) => {
      queryClient.setQueryData(keys.setup, { needsSetup: false })
      adoptSession(queryClient, session)
    },
  })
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

/** One base, with the workspace it belongs to. */
export function useBase(baseId: string | undefined) {
  return useQuery({
    queryKey: ['base', baseId ?? ''],
    queryFn: async () => unwrap(getBase({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined,
    staleTime: 60_000,
  })
}

export function useTables(baseId: string | undefined) {
  return useQuery({
    queryKey: keys.tables(baseId ?? ''),
    queryFn: async () => unwrap(listTables({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined,
  })
}

/** The overview of a base: its tables with their views, and what of it is in the trash. */
export function useBaseOverview(baseId: string | undefined) {
  return useQuery({
    queryKey: keys.overview(baseId ?? ''),
    queryFn: async () => unwrap(getBaseOverview({ path: { baseId: baseId ?? '' } })),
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

/** How long typing must pause before the base is searched for what was typed. */
const searchPauseMs = 200

/** What a base search found for a text, and how to ask for more. */
export interface BaseSearch {
  baseId: string
  /** The text the results are for: what was typed, trimmed and settled. */
  term: string
  hits: SearchResult[]
  /** Nothing has come back yet for the text. */
  pending: boolean
  /** The next page is on its way. */
  loadingMore: boolean
  /** The server could not answer, and nothing is shown for the text. */
  failed: boolean
  hasMore: boolean
  /** "words" when a large table was searched by whole words and word beginnings. */
  matching?: string
  /** Why a hybrid search answered with text results only (M7-D16). */
  notice?: string
  /** Large tables the results leave out, with the reason. */
  notSearched: SearchSkipped[]
  loadMore: () => void
  retry: () => void
}

/** A table that was not searched is listed once, however many pages say so. */
function uniqueSkipped(list: SearchSkipped[]): SearchSkipped[] {
  const seen = new Set<string>()
  return list.filter((item) => !seen.has(item.tableId) && seen.add(item.tableId))
}

/**
 * Searches a base for records and for table, view and field names, a page at
 * a time. Nothing is asked while the text is empty, and one request is made
 * per burst of typing. The result is undefined without a base.
 */
export function useBaseSearch(
  baseId: string | undefined,
  text: string,
  mode: 'text' | 'meaning' | 'hybrid' = 'text', // M7-D16
): BaseSearch | undefined {
  const typed = text.trim()
  const term = useDebouncedValue(typed, searchPauseMs)
  const search = useInfiniteQuery({
    queryKey: [...keys.search(baseId ?? ''), term, mode],
    queryFn: ({ pageParam }) =>
      unwrap(
        searchBase({
          path: { baseId: baseId ?? '' },
          query: {
            q: term,
            cursor: pageParam || undefined,
            mode: mode === 'text' ? undefined : mode,
          },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last: SearchPage) => last.nextCursor || undefined,
    enabled: Boolean(baseId && term),
    retry: false,
  })
  if (!baseId) return undefined
  return {
    baseId,
    term,
    hits: search.data?.pages.flatMap((page) => page.results ?? []) ?? [],
    // While the text settles, the results are still those of the text before.
    pending: search.isPending || term !== typed,
    loadingMore: search.isFetchingNextPage,
    failed: search.isError,
    hasMore: Boolean(search.hasNextPage),
    matching: search.data?.pages.some((page) => page.matching === 'words') ? 'words' : undefined,
    notice: search.data?.pages.find((page) => page.notice)?.notice,
    notSearched: uniqueSkipped(search.data?.pages.flatMap((page) => page.notSearched ?? []) ?? []),
    loadMore: () => {
      void search.fetchNextPage()
    },
    retry: () => {
      void search.refetch()
    },
  }
}

/** How many pages of labels the grid reads for one table at most. */
export const LINK_LABEL_PAGE_LIMIT = 20
const LINK_PAGE_SIZE = 500

/**
 * One page of a table's records, reduced to one field: what linked records
 * are called. Pages follow each other, so a page waits for the one before it
 * for its cursor.
 */
export function linkLabelPageOptions(
  queryClient: QueryClient,
  tableId: string,
  fieldId: string,
  page: number,
) {
  return queryOptions({
    queryKey: [...keys.links(tableId), 'labels', page],
    queryFn: async (): Promise<RecordsPage> => {
      let cursor: string | undefined
      if (page > 0) {
        const previous = await queryClient.fetchQuery(
          linkLabelPageOptions(queryClient, tableId, fieldId, page - 1),
        )
        if (!previous.nextCursor) return { records: [] }
        cursor = previous.nextCursor
      }
      return unwrap(
        queryRecords({
          path: { tableId },
          body: { fieldIds: [fieldId], limit: LINK_PAGE_SIZE, cursor },
        }),
      )
    },
    staleTime: 30_000,
  })
}

/** The labels of linked records the picker has seen, so a cell can show them at once. */
export function linkKnownOptions(tableId: string) {
  return queryOptions({
    queryKey: keys.linkKnown(tableId),
    // Only the picker writes this; it is a note in the cache, never a request.
    queryFn: () => Promise.resolve<Record<string, string>>({}),
    enabled: false,
    initialData: (): Record<string, string> => ({}),
    staleTime: Number.POSITIVE_INFINITY,
  })
}

export function rememberLinkLabel(
  queryClient: QueryClient,
  tableId: string,
  recordId: string,
  label: string,
) {
  queryClient.setQueryData<Record<string, string>>(keys.linkKnown(tableId), (known) => ({
    ...(known ?? {}),
    [recordId]: label,
  }))
}

/** Searches the records of a table by one field, for the record picker. */
export function searchLinkRecords(
  queryClient: QueryClient,
  input: { tableId: string; fieldId: string; query: string; limit?: number },
) {
  const search = input.query.trim()
  return queryClient.fetchQuery({
    queryKey: [...keys.links(input.tableId), 'search', input.fieldId, search],
    queryFn: () =>
      unwrap(
        queryRecords({
          path: { tableId: input.tableId },
          body: {
            search: search || undefined,
            searchFieldIds: search ? [input.fieldId] : undefined,
            fieldIds: [input.fieldId],
            limit: input.limit ?? 50,
          },
        }),
      ),
    staleTime: 15_000,
  })
}

/** Who links to which record through one one-to-many field, read page by page. */
export function linkClaimsOptions(
  tableId: string,
  fieldId: string,
  relation: 'oneToMany' | 'manyToMany',
) {
  return queryOptions({
    queryKey: keys.linkClaims(tableId, fieldId),
    enabled: relation === 'oneToMany' && Boolean(tableId),
    queryFn: async (): Promise<Map<string, string[]>> => {
      const claims = new Map<string, string[]>()
      let cursor: string | undefined
      for (let page = 0; page < LINK_LABEL_PAGE_LIMIT; page += 1) {
        const result = await unwrap(
          queryRecords({
            path: { tableId },
            body: {
              fieldIds: [fieldId],
              filter: { fieldId, operator: 'isNotEmpty' },
              limit: LINK_PAGE_SIZE,
              cursor,
            },
          }),
        )
        mergeClaims(claims, linkClaims(result.records ?? [], fieldId))
        cursor = result.nextCursor || undefined
        if (!cursor) break
      }
      return claims
    },
    staleTime: 15_000,
  })
}

/**
 * Creates records in a table the picker links to. It is a normal create,
 * outside the undo history of the open table, and it refreshes what every
 * picker and cell knows about that table.
 */
export async function createLinkRecords(
  queryClient: QueryClient,
  tableId: string,
  values: Record<string, unknown>,
) {
  const records = writtenRecords(
    await unwrap(createRecords({ path: { tableId }, body: { records: [{ values }] } })),
  )
  void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
  return records
}

/**
 * Signs in with a password. The answer is a session, or a request for the
 * account's second factor; the server keeps the pending sign-in in a cookie.
 */
export function useSignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { email: string; password: string }) =>
      unwrap(signIn({ body: input })),
    onSuccess: (result) => {
      if (result.session) adoptSession(queryClient, result.session)
    },
  })
}

/** Signs out: on the server, and then everything remembered in the page. */
export function useSignOut() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => signOut(),
    onSettled: () => {
      queryClient.clear()
      queryClient.setQueryData(keys.session, null)
    },
  })
}

export function useCreateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string; icon?: string; color?: string; template?: string }) =>
      unwrap(createBase({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) =>
      queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) }),
  })
}

/** Imports a template document as a new base. The request names the records it stores. */
export function useImportBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: ImportBaseRequest) =>
      unwrap(importBaseTemplate({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) => {
      void queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) })
      void queryClient.invalidateQueries({ queryKey: keys.trash(base.workspaceId) })
    },
  })
}

/**
 * Stores a base as a template file: its tables, fields and shared views,
 * and with includeRecords what the tables hold.
 */
export function useExportTemplate() {
  return useMutation({
    mutationFn: async (input: { baseId: string; includeRecords: boolean }) =>
      downloadTemplate(input.baseId, input.includeRecords),
  })
}

export function useUpdateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { baseId: string; name?: string; icon?: string; color?: string }) => {
      const { baseId, ...body } = input
      return unwrap(updateBase({ path: { baseId }, body }))
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
      }
    },
  })
}

export function useTrashBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (baseId: string) => {
      const res = await trashBase({ path: { baseId } })
      if (!res.response?.ok) {
        await unwrap(Promise.resolve(res))
      }
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
      }
    },
  })
}

export function useTrash(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.trash(workspaceId ?? ''),
    queryFn: async () => unwrap(listTrash({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined && enabled,
  })
}

export function useWorkspaceMembers(workspaceId: string | undefined) {
  return useQuery({
    queryKey: keys.members(workspaceId ?? ''),
    queryFn: async () => unwrap(listWorkspaceMembers({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined,
    staleTime: 60_000,
  })
}

export type MemberChange =
  | { kind: 'role'; userId: string; role: WorkspaceMember['role'] }
  | { kind: 'remove'; userId: string }
  | { kind: 'leave' }

/** Changes a member's role, removes a member, or leaves the workspace. */
export function useManageMembers(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: MemberChange) => {
      const path = { workspaceId: workspaceId ?? '' }
      switch (change.kind) {
        case 'role':
          return unwrap(
            updateWorkspaceMember({
              path: { ...path, userId: change.userId },
              body: { role: change.role },
            }),
          )
        case 'remove':
          return unwrap(removeWorkspaceMember({ path: { ...path, userId: change.userId } }))
        case 'leave':
          return unwrap(leaveWorkspace({ path }))
      }
    },
    onSettled: () => {
      // A change of one's own role changes what the session allows.
      void queryClient.invalidateQueries({ queryKey: keys.members(workspaceId ?? '') })
      void queryClient.invalidateQueries({ queryKey: keys.session })
    },
  })
}

/** The base roles and table and field rules of a base, for owners and admins. */
export function useBasePermissions(baseId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.permissions(baseId ?? ''),
    queryFn: async () => unwrap(getBasePermissions({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined && enabled,
  })
}

export type PermissionChange =
  | { kind: 'baseRole'; userId: string; role: BaseRoleRequest['role'] }
  | { kind: 'table'; tableId: string; body: TableAccessRequest }

/**
 * Sets a member's role in a base or replaces the rules of a table. What the
 * signed-in user sees of the base may change with it, so everything is
 * loaded again.
 */
export function useChangePermissions(baseId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: PermissionChange): Promise<BasePermissions> => {
      switch (change.kind) {
        case 'baseRole':
          return unwrap(
            setBaseRole({
              path: { baseId: baseId ?? '', userId: change.userId },
              body: { role: change.role },
            }),
          )
        case 'table':
          return unwrap(
            setTablePermissions({ path: { tableId: change.tableId }, body: change.body }),
          )
      }
    },
    onSuccess: (permissions) => {
      queryClient.setQueryData(keys.permissions(baseId ?? ''), permissions)
    },
    onSettled: () => {
      void queryClient.invalidateQueries()
    },
  })
}

/** The signed-in user's personal access tokens. */
export function useApiTokens(enabled: boolean) {
  return useQuery({
    queryKey: keys.tokens,
    queryFn: async () => unwrap(listApiTokens()),
    enabled,
  })
}

/** Creates a personal access token. The answer holds its secret, shown once. */
export function useCreateApiToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: ApiTokenCreate) => unwrap(createApiToken({ body })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.tokens }),
  })
}

/** Revokes a personal access token. */
export function useRevokeApiToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (tokenId: string) => unwrap(revokeApiToken({ path: { tokenId } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.tokens }),
  })
}

export function useRestoreTrash(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (trashId: string) => unwrap(restoreFromTrash({ path: { trashId } })),
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
      }
      void queryClient.invalidateQueries({ queryKey: ['tables'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      void queryClient.invalidateQueries({ queryKey: ['table'] })
      void queryClient.invalidateQueries({ queryKey: ['records'] })
    },
  })
}

export function usePurgeTrash(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (trashId: string) => {
      const res = await purgeFromTrash({ path: { trashId } })
      if (!res.response?.ok) {
        await unwrap(Promise.resolve(res))
      }
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
      }
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
    },
  })
}

export function useCreateTable(baseId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string; storage?: NewTableStorage }) =>
      unwrap(createTable({ path: { baseId: baseId ?? '' }, body: input })),
    onSuccess: (table: TableSummary) => {
      void queryClient.invalidateQueries({ queryKey: keys.tables(table.baseId) })
      void queryClient.invalidateQueries({ queryKey: keys.overview(table.baseId) })
    },
  })
}

type TableManagementAction =
  | { kind: 'rename'; tableId: string; name: string }
  | { kind: 'duplicate'; tableId: string; name?: string; includeRecords: boolean }
  | { kind: 'reorder'; ids: string[] }
  | { kind: 'trash'; tableId: string }

/**
 * Changes the tables of a base. A rename answers with the renamed table and a
 * duplicate with the new one, so the page can open it; the others answer with
 * nothing. The table list and the overview are fetched again on success, and
 * on failure too, so the page never shows an order or a name the server refused.
 */
export function useManageTables(baseId: string | undefined) {
  const queryClient = useQueryClient()
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: keys.tables(baseId ?? '') })
    void queryClient.invalidateQueries({ queryKey: keys.overview(baseId ?? '') })
  }
  return useMutation({
    mutationFn: async (action: TableManagementAction) => {
      switch (action.kind) {
        case 'rename':
          return unwrap(
            renameTable({ path: { tableId: action.tableId }, body: { name: action.name } }),
          )
        case 'duplicate':
          return unwrap(
            duplicateTable({
              path: { tableId: action.tableId },
              body: { name: action.name, includeRecords: action.includeRecords },
            }),
          )
        case 'reorder': {
          const res = await reorderTables({
            path: { baseId: baseId ?? '' },
            body: { ids: action.ids },
          })
          if (!res.response?.ok) await unwrap(Promise.resolve(res))
          return undefined
        }
        case 'trash': {
          const res = await trashTable({ path: { tableId: action.tableId } })
          if (!res.response?.ok) await unwrap(Promise.resolve(res))
          return undefined
        }
      }
    },
    onMutate: async (action) => {
      if (action.kind !== 'reorder') return
      // The new order shows at once, and comes back to the old one when refused.
      await queryClient.cancelQueries({ queryKey: keys.tables(baseId ?? '') })
      await queryClient.cancelQueries({ queryKey: keys.overview(baseId ?? '') })
      const order = new Map(action.ids.map((id, index) => [id, index]))
      const sort = <T extends TableSummary>(tables: T[]) =>
        [...tables].sort(
          (a, b) => (order.get(a.id) ?? action.ids.length) - (order.get(b.id) ?? action.ids.length),
        )
      const previous = {
        tables: queryClient.getQueryData<TableSummary[]>(keys.tables(baseId ?? '')),
        overview: queryClient.getQueryData<BaseOverview>(keys.overview(baseId ?? '')),
      }
      queryClient.setQueryData<TableSummary[]>(keys.tables(baseId ?? ''), (tables) =>
        tables ? sort(tables) : tables,
      )
      queryClient.setQueryData<BaseOverview>(keys.overview(baseId ?? ''), (overview) =>
        overview ? { ...overview, tables: sort(overview.tables ?? []) } : overview,
      )
      return previous
    },
    onError: (_error, _action, context) => {
      if (context) {
        queryClient.setQueryData(keys.tables(baseId ?? ''), context.tables)
        queryClient.setQueryData(keys.overview(baseId ?? ''), context.overview)
      }
      refresh()
    },
    onSuccess: (_table, action) => {
      if (action.kind === 'trash') {
        // The trashed table's own query is left alone: fetching it again would
        // only be refused, and the page leaves it for another table.
        void queryClient.invalidateQueries({ queryKey: ['trash'] })
      }
      if (action.kind === 'rename') {
        // The table's own name is what the page title and the tab show.
        queryClient.setQueryData<Table>(keys.table(action.tableId), (table) =>
          table ? { ...table, name: action.name } : table,
        )
        void queryClient.invalidateQueries({ queryKey: keys.table(action.tableId) })
      }
      refresh()
    },
  })
}

export function useCreateField(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      name: string
      type: string
      description?: string
      options?: unknown
      required?: boolean
      unique?: boolean
      defaultValue?: unknown
    }) => unwrap(createField({ path: { tableId }, body: input })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useChangeField(tableId: string) {
  const queryClient = useQueryClient()
  const again = () => {
    void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
  }
  const change = useMutation({
    mutationFn: async (input: { fieldId: string } & UpdateFieldInputBody) => {
      const { fieldId, ...changes } = input
      return unwrap(updateField({ path: { fieldId }, body: changes }))
    },
    onSuccess: again,
  })
  const remove = useMutation({
    mutationFn: async (fieldId: string) => {
      const res = await trashField({ path: { fieldId } })
      if (!res.response?.ok) {
        await unwrap(Promise.resolve(res))
      }
    },
    onSuccess: again,
  })
  return { change, remove }
}

export function useDuplicateField(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { fieldId: string; name?: string; copyValues?: boolean }) =>
      unwrap(
        duplicateField({
          path: { fieldId: input.fieldId },
          body: { name: input.name, copyValues: input.copyValues },
        }),
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
    },
  })
}

export function useReorderFields(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) =>
      unwrap(reorderFields({ path: { tableId }, body: { ids } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useFieldConversion(tableId: string) {
  const queryClient = useQueryClient()
  const preview = useMutation({
    mutationFn: (input: { fieldId: string } & PreviewFieldConversionInputBody) => {
      const { fieldId, ...body } = input
      return unwrap(previewFieldConversion({ path: { fieldId }, body }))
    },
  })
  const confirm = useMutation({
    mutationFn: (input: { fieldId: string; token: string } & PreviewFieldConversionInputBody) => {
      const { fieldId, ...body } = input
      return unwrap(confirmFieldConversion({ path: { fieldId }, body }))
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
    },
  })
  // #79: a conversion that runs in the background can be cancelled until the swap.
  const cancel = useMutation({
    mutationFn: (fieldId: string) => unwrap(cancelFieldConversion({ path: { fieldId } })),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
  })
  return { preview, confirm, cancel }
}

/** What depends on a field, directly and through other dependent fields. A preview may be stale, so it is fetched again every time it is shown. */
export function useFieldImpact(fieldId: string | undefined) {
  return useQuery({
    queryKey: keys.fieldImpact(fieldId ?? ''),
    queryFn: async () => unwrap(getFieldImpact({ path: { fieldId: fieldId ?? '' } })),
    enabled: fieldId !== undefined,
    staleTime: 0,
  })
}

/**
 * What depends on a table: the links of other tables that point at it, and the
 * fields that read its fields, directly and through other dependent fields.
 * Fetched again every time it is shown, like the impact of a field.
 */
export function useTableImpact(tableId: string | undefined) {
  return useQuery({
    queryKey: keys.tableImpact(tableId ?? ''),
    queryFn: async () => unwrap(getTableImpact({ path: { tableId: tableId ?? '' } })),
    enabled: tableId !== undefined,
    staleTime: 0,
  })
}

export function useAddSelectOption(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { fieldId: string; name: string; color?: string }) =>
      unwrap(
        addSelectOption({
          path: { fieldId: input.fieldId },
          body: { name: input.name, color: input.color },
        }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useMergeSelectOptions(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      fieldId: string
      sourceOptionIds: string[]
      targetOptionId: string
      expectedOptions?: Record<string, unknown>
    }) =>
      unwrap(
        mergeSelectOptions({
          path: { fieldId: input.fieldId },
          body: {
            sourceOptionIds: input.sourceOptionIds,
            targetOptionId: input.targetOptionId,
            expectedOptions: input.expectedOptions,
          },
        }),
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
    },
  })
}

export function useUpdateView(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      viewId: string
      name?: string
      config?: unknown
      locked?: boolean
    }) => {
      const { viewId, ...body } = input
      return unwrap(updateView({ path: { viewId }, body }))
    },
    onMutate: async (input) => {
      await queryClient.cancelQueries({ queryKey: keys.table(tableId) })
      const previous = queryClient.getQueryData<Table>(keys.table(tableId))
      if (previous) {
        queryClient.setQueryData<Table>(keys.table(tableId), {
          ...previous,
          views: (previous.views ?? []).map((v) =>
            v.id === input.viewId
              ? {
                  ...v,
                  ...(input.name !== undefined ? { name: input.name } : {}),
                  ...(input.config !== undefined ? { config: input.config } : {}),
                  ...(input.locked !== undefined ? { locked: input.locked } : {}),
                }
              : v,
          ),
        })
      }
      return { previous }
    },
    onError: (_err, _input, context) => {
      if (context?.previous) {
        queryClient.setQueryData(keys.table(tableId), context.previous)
      }
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<Table>(keys.table(tableId), (prev) =>
        prev
          ? {
              ...prev,
              views: (prev.views ?? []).map((v) => (v.id === updated.id ? updated : v)),
            }
          : prev,
      )
    },
  })
}

type ViewManagementAction =
  | { kind: 'create'; name: string; type: View['kind']; personal: boolean }
  | { kind: 'duplicate'; viewId: string; name: string }
  | { kind: 'reorder'; ids: string[]; personal: boolean }
  | { kind: 'trash'; viewId: string }

export function useManageViews(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (action: ViewManagementAction) => {
      switch (action.kind) {
        case 'create':
          return unwrap(
            createView({
              path: { tableId },
              body: { name: action.name, kind: action.type, personal: action.personal },
            }),
          )
        case 'duplicate':
          return unwrap(
            duplicateView({ path: { viewId: action.viewId }, body: { name: action.name } }),
          )
        case 'reorder': {
          const res = await reorderViews({
            path: { tableId },
            body: { ids: action.ids, personal: action.personal },
          })
          if (!res.response?.ok) await unwrap(Promise.resolve(res))
          return undefined
        }
        case 'trash': {
          const res = await trashView({ path: { viewId: action.viewId } })
          if (!res.response?.ok) await unwrap(Promise.resolve(res))
          return undefined
        }
      }
    },
    onSuccess: (_view, action) => {
      if (action.kind === 'trash') void queryClient.invalidateQueries({ queryKey: ['trash'] })
      return queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
    onError: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useCreateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: { records: { values: ApiRecord['values'] }[]; formViewId?: string }) =>
      writtenRecords(await unwrap(createRecords({ path: { tableId }, body }))),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
      return queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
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
      void queryClient.invalidateQueries({ queryKey: keys.recordDetails(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
      return queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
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
      void queryClient.invalidateQueries({ queryKey: keys.recordDetails(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
      return queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
    },
  })
}

// M6-A02: a write answers with the records, or with what it would do when it
// is a dry run. The page never asks for a dry run, so the second is empty here.
function writtenRecords(answer: ApiRecord[] | null | object): ApiRecord[] {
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
      void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.recordDetails(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
    },
    onSuccess: (stored) => {
      void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
      void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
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
      void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
      // A write may have changed a claim or, in a self-link, a label.
      void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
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
