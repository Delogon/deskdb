import { Server } from 'lucide-react'
import { useAdminSystem } from '../../../lib/api/adminOps'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote } from '../shared'
import { SystemLogLevels } from './SystemLogLevels'

/** "3d 4h 5m" for a number of seconds. */
function uptime(seconds: number): string {
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  return [d ? `${d}d` : '', d || h ? `${h}h` : '', `${m}m`].filter(Boolean).join(' ')
}

/** Version, runtime, effective configuration and log levels. */
export function SystemSection() {
  const { t } = useI18n()
  const system = useAdminSystem()
  if (system.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (system.error || !system.data) return <ErrorNote error={system.error} />
  const s = system.data
  const facts: [string, string][] = [
    [t.opsSystemVersion, s.version || '–'],
    [t.opsSystemCommit, s.commit ? s.commit.slice(0, 12) : '–'],
    [t.opsSystemGo, s.goVersion],
    [t.opsSystemPostgres, s.postgresVersion],
    [
      t.opsSystemBackupTools,
      s.backupTools.ok
        ? fill(t.opsSystemBackupToolsOk, {
            client: s.backupTools.clientMajor ?? 0,
            server: s.backupTools.serverMajor ?? 0,
          })
        : (s.backupTools.problem ?? '–'),
    ],
    [t.opsSystemProfile, s.profile],
    [t.opsSystemUptime, uptime(s.uptimeSeconds)],
  ]

  return (
    <div className="space-y-8">
      <dl className="grid max-w-xl grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 text-sm">
        {facts.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-[var(--db-text-muted)]">{label}</dt>
            <dd className="font-mono text-xs leading-5">{value}</dd>
          </div>
        ))}
      </dl>

      <SystemLogLevels />

      <section className="space-y-2">
        <div>
          <h3 className="text-sm font-semibold">{t.opsSystemConfig}</h3>
          <p className="text-xs text-[var(--db-text-muted)]">{t.opsSystemConfigHint}</p>
        </div>
        <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">{t.opsSystemConfig}</caption>
            <tbody>
              {(s.config ?? []).map((c) => (
                <tr
                  key={c.key}
                  className="border-t border-[var(--db-border-subtle)] first:border-t-0"
                >
                  <th scope="row" className="px-3 py-1.5 font-mono text-xs font-medium">
                    {c.key}
                  </th>
                  <td className="break-all px-3 py-1.5 font-mono text-xs">{c.value}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'system',
  label: 'opsSectionSystem',
  icon: Server,
  order: 90,
  Component: SystemSection,
}
