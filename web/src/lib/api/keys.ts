// What is fetched is named by a key, so that a change can fetch again exactly what it concerns.
import type { QueryClient } from '@tanstack/react-query'

/**
 * Everything the page knows about one table's data sits under one root,
 * `['table-data', tableId]`: its records, groups, summaries, single records,
 * what the record picker knows, and what the chart, network and tree views
 * ask of it. A write to the table refreshes it all with `invalidateTableData`.
 */
const tableData = (tableId: string) => ['table-data', tableId] as const

export const keys = {
  setup: ['setup'] as const,
  session: ['session'] as const,
  members: (workspaceId: string) => ['members', workspaceId] as const,
  tokens: ['api-tokens'] as const,
  bases: (workspaceId: string) => ['bases', workspaceId] as const,
  base: (baseId: string) => ['base', baseId] as const,
  tables: (baseId: string) => ['tables', baseId] as const,
  overview: (baseId: string) => ['overview', baseId] as const,
  table: (tableId: string) => ['table', tableId] as const,
  tableData,
  records: (tableId: string) => [...tableData(tableId), 'records'] as const,
  record: (tableId: string, recordId: string) =>
    [...tableData(tableId), 'record', recordId] as const,
  groups: (tableId: string) => [...tableData(tableId), 'groups'] as const,
  summaries: (tableId: string) => [...tableData(tableId), 'summaries'] as const,
  /** The answer of the aggregate endpoint: the chart view's data. */
  aggregate: (tableId: string, body: unknown) =>
    [...tableData(tableId), 'aggregate', body] as const,
  /** The answer of the link walk of a base from one table: the network and tree views' data. */
  graph: (tableId: string, request: unknown) => [...tableData(tableId), 'graph', request] as const,
  /** One branch of a tree view. */
  branch: (tableId: string, request: unknown) =>
    [...tableData(tableId), 'branch', request] as const,
  fieldImpact: (fieldId: string) => ['field-impact', fieldId] as const,
  tableImpact: (tableId: string) => ['table-impact', tableId] as const,
  search: (baseId: string) => ['search', baseId] as const,
  permissions: (baseId: string) => ['permissions', baseId] as const,
  trash: (workspaceId: string) => ['trash', workspaceId] as const,
  /** What the record picker needs about a table's records; refetched with its records. */
  links: (tableId: string) => [...tableData(tableId), 'links'] as const,
  linkKnown: (tableId: string) => [...tableData(tableId), 'links', 'known'] as const,
  linkClaims: (tableId: string, fieldId: string) =>
    [...tableData(tableId), 'links', 'claims', fieldId] as const,
}

/**
 * Fetches a table's data again, all of it, after the table changed. Without a
 * table it is every table's, for a change that reaches across them.
 */
export function invalidateTableData(queryClient: QueryClient, tableId?: string) {
  return queryClient.invalidateQueries({
    queryKey: tableId === undefined ? ['table-data'] : keys.tableData(tableId),
  })
}
