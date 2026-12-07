import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap, unwrapEmpty } from './errors'
import {
  type BaseOverview,
  createTable,
  duplicateTable,
  getBaseOverview,
  getTable,
  getTableImpact,
  listTables,
  type NewTableStorage,
  renameTable,
  reorderTables,
  type Table,
  type TableSummary,
  trashTable,
} from './generated'
import { keys } from './keys'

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
          await unwrapEmpty(
            reorderTables({
              path: { baseId: baseId ?? '' },
              body: { ids: action.ids },
            }),
          )
          return undefined
        }
        case 'trash': {
          await unwrapEmpty(trashTable({ path: { tableId: action.tableId } }))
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
