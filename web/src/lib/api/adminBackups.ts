// The admin panel's Backups section (#83): settings, "Back up now", the run
// history, the restore command and download links for local archives.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type BackupOverview,
  type BackupRun,
  type BackupSettingsUpdate,
  createAdminBackupDownloadLink,
  getAdminBackupRestoreCommand,
  getAdminBackups,
  startAdminBackup,
  updateAdminBackupSettings,
} from './generated'

export type { BackupOverview, BackupRun, BackupSettingsUpdate }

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
