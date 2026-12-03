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
import { ApiError, unwrap } from './errors'
import {
  type Record as ApiRecord,
  addSelectOption,
  type Base,
  confirmFieldConversion,
  createBase,
  createField,
  createRecords,
  createTable,
  createView,
  deleteRecords,
  duplicateField,
  duplicateView,
  type Field,
  getRecord,
  getSession,
  getSetupStatus,
  getTable,
  listBases,
  listTables,
  listTrash,
  listWorkspaceMembers,
  mergeSelectOptions,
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
  reorderFields,
  reorderViews,
  restoreFromTrash,
  restoreTrashedRecords,
  type SessionInfo,
  setup,
  signIn,
  signOut,
  type Table,
  type TableSummary,
  type TrashItem,
  trashBase,
  trashField,
  trashView,
  type UpdateFieldInputBody,
  updateBase,
  updateField,
  updateRecords,
  updateView,
  type View,
  type WorkspaceMember,
} from './generated'

export type {
  ApiRecord as Record,
  Base,
  Field,
  RecordsQuery,
  SessionInfo,
  Table,
  TableSummary,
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
  bases: (workspaceId: string) => ['bases', workspaceId] as const,
  tables: (baseId: string) => ['tables', baseId] as const,
  table: (tableId: string) => ['table', tableId] as const,
  records: (tableId: string) => ['records', tableId] as const,
  recordDetails: (tableId: string) => ['record-details', tableId] as const,
  record: (tableId: string, recordId: string) =>
    [...keys.recordDetails(tableId), recordId] as const,
  groups: (tableId: string) => ['record-groups', tableId] as const,
  summaries: (tableId: string) => ['record-summaries', tableId] as const,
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

export function useRecordGroups(tableId: string | undefined, query: RecordGroupsQuery) {
  return useQuery({
    queryKey: [...keys.groups(tableId ?? ''), query],
    queryFn: () => unwrap(queryRecordGroups({ path: { tableId: tableId ?? '' }, body: query })),
    enabled: tableId !== undefined && Boolean(query.groupFields?.length),
  })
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

export function useRecordSummaries(tableId: string | undefined, query: RecordSummariesQuery) {
  return useQuery({
    queryKey: [...keys.summaries(tableId ?? ''), query],
    queryFn: () => unwrap(queryRecordSummaries({ path: { tableId: tableId ?? '' }, body: query })),
    enabled: tableId !== undefined && Boolean(query.columns?.length),
  })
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
  const records = await unwrap(
    createRecords({ path: { tableId }, body: { records: [{ values }] } }),
  )
  void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
  return records ?? []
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
    onSettled: () => {
      queryClient.clear()
      queryClient.setQueryData(keys.session, null)
    },
  })
}

export function useCreateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string; icon?: string; color?: string }) =>
      unwrap(createBase({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) =>
      queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) }),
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
    },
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
  return { preview, confirm }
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
      unwrap(createRecords({ path: { tableId }, body })),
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
      unwrap(deleteRecords({ path: { tableId }, body: { ids } })),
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

/**
 * Changes values of records. The page shows the change at once. If the server
 * refuses it, the old values come back and the error is thrown to the caller.
 */
export function useUpdateRecords(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (patches: { id: string; values: ApiRecord['values'] }[]) =>
      unwrap(
        updateRecords({
          path: { tableId },
          body: { records: patches.map(({ id, values }) => ({ id, values })) },
        }),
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
