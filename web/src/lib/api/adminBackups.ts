// The admin panel's Backups section (#83): settings, "Back up now", the run
// history, the restore command and download links for local archives.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type BackupOverview,
  type BackupRun,
  type BackupSettingsUpdate,
  type BackupTarget,
  type BackupTargetInput,
  createAdminBackupDownloadLink,
  createAdminBackupTarget,
  deleteAdminBackupTarget,
  getAdminBackupRestoreCommand,
  getAdminBackups,
  startAdminBackup,
  type TargetKind,
  type TargetTestInput,
  type TargetTestResult,
  testAdminBackupTarget,
  updateAdminBackupSettings,
  updateAdminBackupTarget,
} from './generated'

export type {
  BackupOverview,
  BackupRun,
  BackupSettingsUpdate,
  BackupTarget,
  BackupTargetInput,
  TargetKind,
  TargetTestInput,
  TargetTestResult,
}

const key = ['admin', 'backups'] as const

/** True while a run is queued, running or waiting to retry. */
export function hasActiveRun(overview: BackupOverview | undefined): boolean {
  return (overview?.runs ?? []).some((r) => ['queued', 'running', 'retrying'].includes(r.status))
}

export function useAdminBackups() {
  return useQuery({
    queryKey: key,
    queryFn: async () => unwrap(getAdminBackups()),
    // Look again while a backup is under way.
    refetchInterval: (query) => (hasActiveRun(query.state.data) ? 3_000 : false),
  })
}

export function useUpdateBackupSettings() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: BackupSettingsUpdate) => unwrap(updateAdminBackupSettings({ body })),
    onSuccess: (data) => queryClient.setQueryData(key, data),
  })
}

export function useStartBackup() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(startAdminBackup()),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: key }),
  })
}

/** The exact `deskdb restore` command for one archive. */
export function useRestoreCommand() {
  return useMutation({
    mutationFn: async (runId: string) => unwrap(getAdminBackupRestoreCommand({ path: { runId } })),
  })
}

/** A short-lived link to a local archive. */
export function useDownloadLink() {
  return useMutation({
    mutationFn: async (runId: string) => unwrap(createAdminBackupDownloadLink({ path: { runId } })),
  })
}

// M5-S07: further (off-site) targets.

/** Writes, reads back and deletes a small object on the target of a form. Saves nothing. */
export function useTestBackupTarget() {
  return useMutation({
    mutationFn: async (body: TargetTestInput) => unwrap(testAdminBackupTarget({ body })),
  })
}

export function useSaveBackupTarget() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, body }: { id?: string; body: BackupTargetInput }) =>
      id
        ? unwrap(updateAdminBackupTarget({ path: { targetId: id }, body }))
        : unwrap(createAdminBackupTarget({ body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: key }),
  })
}

export function useDeleteBackupTarget() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrap(deleteAdminBackupTarget({ path: { targetId: id } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: key }),
  })
}
