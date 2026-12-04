// Snapshots of a base: take, restore, fork, delete, and the daily setting.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  deleteSnapshot,
  forkSnapshot,
  getSnapshotSettings,
  listSnapshotRuns,
  listSnapshots,
  putSnapshotSettings,
  restoreSnapshot,
  type SnapshotInfo,
  type SnapshotRun,
  type SnapshotSettings,
  takeSnapshot,
} from './generated'

export type { SnapshotInfo, SnapshotRun, SnapshotSettings }

const snapshotKeys = {
  list: (baseId: string) => ['snapshots', baseId] as const,
  runs: (baseId: string) => ['snapshot-runs', baseId] as const,
  settings: (baseId: string) => ['snapshot-settings', baseId] as const,
}

/** Whether a run is still queued or running. */
export function isActiveRun(run: SnapshotRun): boolean {
  return run.state === 'queued' || run.state === 'running'
}

/** The snapshots of a base, newest first. */
export function useSnapshots(baseId: string, enabled: boolean) {
  return useQuery({
    queryKey: snapshotKeys.list(baseId),
    queryFn: async () => unwrap(listSnapshots({ path: { baseId } })),
    enabled,
  })
}

/** The recent jobs of a base. It polls every second while one is under way. */
export function useSnapshotRuns(baseId: string, enabled: boolean) {
  const queryClient = useQueryClient()
  return useQuery({
    queryKey: snapshotKeys.runs(baseId),
    queryFn: async () => {
      const runs = await unwrap(listSnapshotRuns({ path: { baseId } }))
      // A finished job changed the list, and a restore changed the base.
      if ((runs ?? []).every((run) => !isActiveRun(run))) {
        void queryClient.invalidateQueries({ queryKey: snapshotKeys.list(baseId) })
      }
      return runs ?? []
    },
    enabled,
    refetchInterval: (query) => (query.state.data?.some(isActiveRun) ? 1000 : false),
  })
}

/** Starts a job and refreshes the job list so that its progress shows. */
function useStartedJob(baseId: string) {
  const queryClient = useQueryClient()
  return () => {
    void queryClient.invalidateQueries({ queryKey: snapshotKeys.runs(baseId) })
    void queryClient.invalidateQueries({ queryKey: snapshotKeys.list(baseId) })
  }
}

export function useTakeSnapshot(baseId: string) {
  const started = useStartedJob(baseId)
  return useMutation({
    mutationFn: async (name: string) => unwrap(takeSnapshot({ path: { baseId }, body: { name } })),
    onSettled: started,
  })
}

export function useRestoreSnapshot(baseId: string) {
  const started = useStartedJob(baseId)
  return useMutation({
    mutationFn: async (snapshotId: string) => unwrap(restoreSnapshot({ path: { snapshotId } })),
    onSettled: started,
  })
}

export function useForkSnapshot(baseId: string) {
  const started = useStartedJob(baseId)
  return useMutation({
    mutationFn: async (input: { snapshotId: string; workspaceId: string; name: string }) =>
      unwrap(
        forkSnapshot({
          path: { snapshotId: input.snapshotId },
          body: { workspaceId: input.workspaceId, name: input.name },
        }),
      ),
    onSettled: started,
  })
}

export function useDeleteSnapshot(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (snapshotId: string) => unwrap(deleteSnapshot({ path: { snapshotId } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: snapshotKeys.list(baseId) }),
  })
}

export function useSnapshotSettings(baseId: string, enabled: boolean) {
  return useQuery({
    queryKey: snapshotKeys.settings(baseId),
    queryFn: async () => unwrap(getSnapshotSettings({ path: { baseId } })),
    enabled,
  })
}

export function useSaveSnapshotSettings(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: SnapshotSettings) =>
      unwrap(putSnapshotSettings({ path: { baseId }, body })),
    onSettled: () =>
      void queryClient.invalidateQueries({ queryKey: snapshotKeys.settings(baseId) }),
  })
}
