// Table health: the health of the tables of a base, what a person may
// do about a finding, and the instance-wide list for administrators.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap, unwrapEmpty } from './errors'
import {
  type AdminOverview,
  applyHealthAction,
  type BaseHealth,
  cancelAdminHeavyJob,
  cancelHealthJob,
  dismissHealthFinding,
  type FindingView,
  getAdminTableHealth,
  getBaseHealth,
  type HeavyStatus,
  type TableHealth,
} from './generated'

export type { AdminOverview, BaseHealth, FindingView, HeavyStatus, TableHealth }

export const healthKeys = {
  base: (baseId: string) => ['table-health', baseId] as const,
  admin: ['admin', 'table-health'] as const,
}

/** True while a job is queued or running: the lists then refresh by themselves. */
function hasOpenJobs(jobs: readonly HeavyStatus[] | undefined) {
  return (jobs ?? []).some((j) => j.state === 'queued' || j.state === 'running')
}

/** The health of every table of a base the person may see. */
export function useBaseHealth(baseId: string | undefined) {
  return useQuery({
    queryKey: healthKeys.base(baseId ?? ''),
    enabled: Boolean(baseId),
    queryFn: async ({ client }) => {
      const health = await unwrap(getBaseHealth({ path: { baseId: baseId ?? '' } }))
      // The server counts what this request saw, so the badge is asked after it (M8-P20).
      void client.invalidateQueries({
        queryKey: [...healthKeys.base(baseId ?? ''), 'suggestion-count'],
      })
      return health
    },
    // Progress of a running job is polled; nothing else changes by itself.
    refetchInterval: (query) => {
      const data = query.state.data
      const open = hasOpenJobs(data?.jobs) || (data?.tables ?? []).some((t) => hasOpenJobs(t.jobs))
      return open ? 3000 : false
    },
  })
}

/** Applies a finding's action, dismisses a kind of finding, or cancels a job. */
export function useHealthActions(baseId: string) {
  const queryClient = useQueryClient()
  const refresh = () => queryClient.invalidateQueries({ queryKey: healthKeys.base(baseId) })
  const apply = useMutation({
    mutationFn: async (a: { tableId: string; kind: string; fieldIds: string[] }) =>
      unwrap(
        applyHealthAction({
          path: { baseId, tableId: a.tableId },
          body: { kind: a.kind, fieldIds: a.fieldIds },
        }),
      ),
    onSuccess: refresh,
  })
  const dismiss = useMutation({
    mutationFn: async (a: { tableId: string; kind: string }) =>
      unwrap(
        dismissHealthFinding({ path: { baseId, tableId: a.tableId }, body: { kind: a.kind } }),
      ),
    onSuccess: refresh,
  })
  const cancel = useMutation({
    mutationFn: async (jobId: string) => {
      await unwrapEmpty(cancelHealthJob({ path: { baseId, jobId } }))
    },
    onSuccess: refresh,
  })
  return { apply, dismiss, cancel }
}

/** The largest tables, the tables that need attention and the running jobs. */
export function useAdminTableHealth() {
  return useQuery({
    queryKey: healthKeys.admin,
    queryFn: async () => unwrap(getAdminTableHealth()),
    refetchInterval: (query) => (hasOpenJobs(query.state.data?.jobs) ? 3000 : 30_000),
  })
}

export function useCancelAdminJob() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (jobId: string) => {
      await unwrapEmpty(cancelAdminHeavyJob({ path: { jobId } }))
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: healthKeys.admin }),
  })
}
