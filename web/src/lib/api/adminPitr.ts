// M5-S12: point-in-time recovery in the admin panel's Backups section: the
// recoverable window, the archive lag, the base backups and the gaps.
import { useQuery } from '@tanstack/react-query'
import { unwrap } from './errors'
import { type BaseRecord, type Gap, getAdminBackupsPitr, type Status } from './generated'

export type PitrStatus = Status
export type { BaseRecord as PitrBaseBackup, Gap as PitrGap }

export function usePitrStatus() {
  return useQuery({
    queryKey: ['admin', 'backups', 'pitr'] as const,
    queryFn: async () => unwrap(getAdminBackupsPitr()),
    // The lag moves by itself; look again now and then.
    refetchInterval: 30_000,
  })
}

/** The restore command for a moment: `<time>` replaced, the rest as the server wrote it. */
export function restoreCommandFor(template: string, at: string): string {
  return at ? template.replace('<time>', at) : template
}
