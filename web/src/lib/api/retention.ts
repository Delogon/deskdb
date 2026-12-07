// Retention of time series tables and summary tables (M7-D14).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  createTableSummary,
  deleteTableSummary,
  getTableRetention,
  getTableSummary,
  type Preview,
  previewTableRetention,
  type RetentionState,
  refreshTableSummary,
  type SummaryInput,
  type SummaryState,
  setTableRetention,
} from './generated'

export type { Preview, RetentionState, SummaryInput, SummaryState }

export const retentionKeys = {
  retention: (tableId: string) => ['retention', tableId] as const,
  summary: (tableId: string) => ['summary', tableId] as const,
}

export function useRetention(baseId: string, tableId: string, enabled = true) {
  return useQuery({
    queryKey: retentionKeys.retention(tableId),
    enabled,
    queryFn: async () => unwrap(getTableRetention({ path: { baseId, tableId } })),
  })
}

/** What a retention of some days would remove at its first run. */
export function useRetentionPreview(baseId: string, tableId: string, days: number | undefined) {
  return useQuery({
    queryKey: [...retentionKeys.retention(tableId), 'preview', days] as const,
    enabled: days !== undefined && days >= 1 && days <= 36500,
    queryFn: async () =>
      unwrap(previewTableRetention({ path: { baseId, tableId }, query: { days: days ?? 1 } })),
  })
}

export function useSetRetention(baseId: string, tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: { days: number | null; confirm?: string }) =>
      unwrap(setTableRetention({ path: { baseId, tableId }, body })),
    onSuccess: (data) => queryClient.setQueryData(retentionKeys.retention(tableId), data),
  })
}

export function useSummary(baseId: string, tableId: string, enabled = true) {
  return useQuery({
    queryKey: retentionKeys.summary(tableId),
    enabled,
    queryFn: async () => unwrap(getTableSummary({ path: { baseId, tableId } })),
    refetchInterval: (query) => (query.state.data?.state === 'filling' ? 2000 : false),
  })
}

export function useCreateSummary(baseId: string, tableId: string) {
  return useMutation({
    mutationFn: async (body: SummaryInput) =>
      unwrap(createTableSummary({ path: { baseId, tableId }, body })),
  })
}

export function useRefreshSummary(baseId: string, tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(refreshTableSummary({ path: { baseId, tableId } })),
    onSuccess: (data) => queryClient.setQueryData(retentionKeys.summary(tableId), data),
  })
}

export function useDeleteSummary(baseId: string, tableId: string) {
  return useMutation({
    mutationFn: async () => unwrap(deleteTableSummary({ path: { baseId, tableId } })),
  })
}
