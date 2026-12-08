// What the chart, network and tree views ask of a table. Their queries sit under
// the table's data (keys.ts), so a write to the table, or a change another person
// makes to it, fetches them again.
import { queryOptions } from '@tanstack/react-query'
import { traverse } from '../graph'
import { unwrap } from './errors'
import {
  type AggregateAnswer,
  type AggregateQuery,
  aggregateRecords,
  type Filter,
  queryRecords,
  type Request as TraverseRequest,
} from './generated'
import { keys } from './keys'

/** Counts and totals of a table's records in groups: what a chart draws. */
export function aggregateOptions(tableId: string, body: AggregateQuery) {
  return queryOptions<AggregateAnswer>({
    queryKey: keys.aggregate(tableId, body),
    queryFn: () => unwrap(aggregateRecords({ path: { tableId }, body })),
  })
}

/** The most records the start of a network may name. */
export const MAX_NETWORK_START = 20

/** The records a network view starts from, when the view's filter or search picks them. */
export function networkStartOptions(input: {
  tableId: string
  filter?: Filter
  search?: string
  /** The field the records are searched by. */
  primaryId?: string
  /** How many records to start from; at most MAX_NETWORK_START. */
  limit?: number
}) {
  const { tableId, filter, search, primaryId, limit = MAX_NETWORK_START } = input
  return queryOptions({
    queryKey: keys.graph(tableId, { start: true, filter, search, primaryId, limit }),
    queryFn: async () => {
      const page = await unwrap(
        queryRecords({
          path: { tableId },
          body: {
            limit,
            filter,
            search: search || undefined,
            searchFieldIds: search && primaryId ? [primaryId] : undefined,
            fieldIds: [],
          },
        }),
      )
      return {
        ids: (page.records ?? []).map((record) => record.id),
        more: Boolean(page.nextCursor),
      }
    },
  })
}

/** The records around some start records, walked over the base's links: what a network draws. */
export function graphOptions(baseId: string, tableId: string, body: TraverseRequest) {
  return queryOptions({
    queryKey: keys.graph(tableId, { baseId, ...body }),
    queryFn: () => traverse(baseId, body),
  })
}
