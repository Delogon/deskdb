// Large-table mode (M7-D08): how a count reads, edits and deletes over a
// filter that run as jobs, and how long a table keeps its change history.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type BulkJob,
  type BulkRecordsRequest,
  cancelBulkRecords,
  getBulkRecords,
  getTableHistoryKeep,
  type HistoryKeep,
  setTableHistoryKeep,
  startBulkRecords,
} from './generated'

export type { BulkJob, BulkRecordsRequest, HistoryKeep }

/** What a record count is: exact, "at least" (capped) or the planner's estimate. */
export type CountKind = 'exact' | 'capped' | 'estimate'

/** The problem type of a list that was too slow for a large table. */
export const SLOW_LIST_PROBLEM = 'urn:deskdb:problem:slow-list'

/**
 * A count the way a person reads it: "1,234", "10,000+" for a capped count and
 * "about 2.1 million" for an estimate. The words come from the caller.
 */
export function formatCount(
  total: number,
  kind: CountKind | undefined,
  locale: string,
  about: (n: string) => string,
): string {
  if (kind === 'capped') return `${new Intl.NumberFormat(locale).format(total)}+`
  if (kind === 'estimate') {
    const compact = new Intl.NumberFormat(locale, {
      notation: total >= 10_000 ? 'compact' : 'standard',
      compactDisplay: 'long',
      maximumSignificantDigits: 2,
    }).format(total)
    return about(compact)
  }
  return new Intl.NumberFormat(locale).format(total)
}

export const bulkKeys = {
  job: (tableId: string, jobId: string) => ['bulk-job', tableId, jobId] as const,
  keep: (tableId: string) => ['history-keep', tableId] as const,
}

/** Starts an edit or delete over a filter. */
export function useStartBulk(tableId: string) {
  return useMutation({
    mutationFn: async (body: BulkRecordsRequest) =>
      unwrap(startBulkRecords({ path: { tableId }, body })),
  })
}

/** The progress of a bulk job, polled while it runs. */
export function useBulkJob(tableId: string, jobId: string | undefined) {
  return useQuery({
    queryKey: bulkKeys.job(tableId, jobId ?? ''),
    enabled: Boolean(jobId),
    queryFn: async () => unwrap(getBulkRecords({ path: { tableId, jobId: jobId ?? '' } })),
    refetchInterval: (query) => (query.state.data?.state === 'running' ? 1000 : false),
  })
}

export function useCancelBulk(tableId: string) {
  return useMutation({
    mutationFn: async (jobId: string) => unwrap(cancelBulkRecords({ path: { tableId, jobId } })),
  })
}

/** How long a table keeps its change history. */
export function useHistoryKeep(baseId: string, tableId: string, enabled = true) {
  return useQuery({
    queryKey: bulkKeys.keep(tableId),
    enabled,
    queryFn: async () => unwrap(getTableHistoryKeep({ path: { baseId, tableId } })),
  })
}

export function useSetHistoryKeep(baseId: string, tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (days: number | null) =>
      unwrap(setTableHistoryKeep({ path: { baseId, tableId }, body: { days } })),
    onSuccess: (data) => queryClient.setQueryData(bulkKeys.keep(tableId), data),
  })
}
