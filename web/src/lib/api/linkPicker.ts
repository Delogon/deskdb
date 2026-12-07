import { type QueryClient, queryOptions } from '@tanstack/react-query'
import { linkClaims, mergeClaims } from '../links'
import { unwrap } from './errors'
import { createRecords, type Filter, queryRecords, type RecordsPage } from './generated'
import { invalidateTableData, keys } from './keys'
import { writtenRecords } from './records'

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

/** Searching the records of a table by one field: the record picker's list, and the finders of the tree and network views. */
export function linkSearchOptions(input: {
  tableId: string
  fieldId: string
  query: string
  limit?: number
  filter?: Filter
}) {
  const search = input.query.trim()
  return queryOptions({
    queryKey: [
      ...keys.links(input.tableId),
      'search',
      input.fieldId,
      search,
      input.limit,
      input.filter,
    ],
    queryFn: () =>
      unwrap(
        queryRecords({
          path: { tableId: input.tableId },
          body: {
            search: search || undefined,
            searchFieldIds: search ? [input.fieldId] : undefined,
            fieldIds: [input.fieldId],
            limit: input.limit ?? 50,
            filter: input.filter,
          },
        }),
      ),
    staleTime: 15_000,
  })
}

/** Searches the records of a table by one field, for the record picker. */
export function searchLinkRecords(
  queryClient: QueryClient,
  input: Parameters<typeof linkSearchOptions>[0],
) {
  return queryClient.fetchQuery(linkSearchOptions(input))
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
  void invalidateTableData(queryClient, tableId)
  return records
}
