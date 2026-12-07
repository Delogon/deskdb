// Converting a table to a time series or back (M7-D15): the pre-flight, the
// start, the progress of the job and its cancel.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, unwrap } from './errors'
import {
  type Conversion,
  type ConversionBlocker,
  type ConversionNote,
  type ConversionPreflight,
  type ConversionRequest,
  cancelTableConversion,
  getTableConversion,
  previewTableConversion,
  startTableConversion,
} from './generated'

export type {
  Conversion,
  ConversionBlocker,
  ConversionNote,
  ConversionPreflight,
  ConversionRequest,
}

export const conversionKeys = {
  latest: (tableId: string) => ['table-conversion', tableId] as const,
}

/** True while a conversion has not ended. */
export function isLive(c: Conversion | undefined | null): c is Conversion {
  return Boolean(c) && !['done', 'cancelled', 'failed'].includes(c?.phase ?? 'done')
}

/**
 * The latest conversion of a table, or null when it never had one. Polled
 * while it runs; when it ends, the table and its records are fetched again.
 */
export function useTableConversion(tableId: string) {
  const queryClient = useQueryClient()
  return useQuery({
    queryKey: conversionKeys.latest(tableId),
    queryFn: async () => {
      try {
        const c = await unwrap(getTableConversion({ path: { tableId } }))
        const before = queryClient.getQueryData<Conversion | null>(conversionKeys.latest(tableId))
        if (isLive(before) && !isLive(c))
          void queryClient.invalidateQueries({ refetchType: 'active' })
        return c
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null
        throw error
      }
    },
    refetchInterval: (query) => (isLive(query.state.data) ? 2000 : false),
    staleTime: 0,
  })
}

/** The pre-flight: what blocks the conversion, what changes, what it needs. */
export function useConversionPreflight(tableId: string, request: ConversionRequest) {
  return useQuery({
    queryKey: ['table-conversion-preflight', tableId, request] as const,
    queryFn: async () => unwrap(previewTableConversion({ path: { tableId }, body: request })),
    // A changed choice keeps the last answer on screen until the new one.
    placeholderData: (previous) => previous,
    staleTime: 0,
  })
}

/** Starts a conversion (confirmed by the typed name) and cancels the running one. */
export function useConversionActions(tableId: string) {
  const queryClient = useQueryClient()
  const store = (c: Conversion) => queryClient.setQueryData(conversionKeys.latest(tableId), c)
  const start = useMutation({
    mutationFn: async (input: ConversionRequest & { typedName: string }) =>
      unwrap(startTableConversion({ path: { tableId }, body: input })),
    onSuccess: store,
  })
  const cancel = useMutation({
    mutationFn: async () => unwrap(cancelTableConversion({ path: { tableId } })),
    onSuccess: store,
  })
  return { start, cancel }
}
