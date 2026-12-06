import { LockKeyhole } from 'lucide-react'
import { useMemo } from 'react'
import {
  type EncryptionDestination,
  useAdminEncryption,
  useSetEncryptionPolicy,
} from '../../../lib/api/adminEncryption'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote } from '../shared'

const th = 'px-3 py-2 font-medium'

const kindLabels: Record<EncryptionDestination['kind'], keyof Messages> = {
  hybrid: 'encKindHybrid',
  classical: 'encKindClassical',
  local: 'encKindLocal',
  plaintext: 'encKindPlaintext',
}

const classLabels: Record<string, keyof Messages> = {
  database: 'encClassDatabase',
  backup_s3: 'encClassBackupS3',
  backup_webdav: 'encClassBackupWebdav',
  backup_sftp: 'encClassBackupSftp',
  attachments: 'encClassAttachments',
  smtp: 'encClassSmtp',
  sso: 'encClassSso',
  webhook: 'encClassWebhook',
  automation: 'encClassAutomation',
  alerts: 'encClassAlerts',
  update: 'encClassUpdate',
  breach: 'encClassBreach',
  ai: 'encClassAi',
}

/** Post-quantum status: the key exchange of every connection DeskDB makes (M5-S15). */
export function EncryptionSection() {
  const { t, locale } = useI18n()
  const status = useAdminEncryption()
  const setPolicy = useSetEncryptionPolicy()
  const date = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }),
    [locale],
  )
  if (status.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (status.error || !status.data) return <ErrorNote error={status.error} />
  const { inbound, destinations, classes, signing } = status.data
  const label = (c: string) => (classLabels[c] ? t[classLabels[c]] : c)

  return (
    <div className="space-y-6">
      <p className="text-sm">{t.encIntro}</p>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.encInbound}</h3>
        {inbound.mode === 'proxy' ? (
          <>
            <p className="text-sm">{t.encInboundProxy}</p>
            <p className="text-xs text-[var(--db-text-muted)]">{t.encInboundCheck}</p>
            <pre className="overflow-x-auto rounded-lg bg-[var(--db-surface)] p-2.5 font-mono text-xs">
              {inbound.check}
            </pre>
          </>
        ) : inbound.groups.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.encInboundNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.encInbound}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.encColGroup}
                  </th>
                  <th scope="col" className={th}>
                    {t.encColState}
                  </th>
                  <th scope="col" className={th}>
                    {t.encColConnections}
                  </th>
                </tr>
              </thead>
              <tbody>
                {inbound.groups.map((g) => (
                  <tr key={g.id} className="border-t border-[var(--db-border-subtle)]">
                    <td className="px-3 py-2 font-mono text-xs">{g.name}</td>
                    <td className="px-3 py-2">{g.hybrid ? t.encKindHybrid : t.encKindClassical}</td>
                    <td className="px-3 py-2 tabular-nums">{g.count}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.encDestinations}</h3>
        {destinations.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.encNoDestinations}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.encDestinations}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.encColDestination}
                  </th>
                  <th scope="col" className={th}>
                    {t.encColState}
                  </th>
                  <th scope="col" className={th}>
                    {t.encColGroup}
                  </th>
                  <th scope="col" className={th}>
                    {t.encColLastSeen}
                  </th>
                </tr>
              </thead>
              <tbody>
                {destinations.map((d) => (
                  <tr
                    key={`${d.class}/${d.destination}`}
                    data-kind={d.kind}
                    className="border-t border-[var(--db-border-subtle)]"
                  >
                    <th scope="row" className="px-3 py-2 font-medium">
                      {label(d.class)}
                      <span className="block font-mono text-xs font-normal text-[var(--db-text-muted)]">
                        {d.destination}
                      </span>
                    </th>
                    <td className="px-3 py-2">
                      {t[kindLabels[d.kind]]}
                      {d.refusedAt ? (
                        <span className="block text-xs text-[var(--db-danger)]">
                          {fill(t.encRefused, {
                            group: d.refusedGroup ?? '',
                            time: date.format(new Date(d.refusedAt)),
                          })}
                        </span>
                      ) : null}
                    </td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {d.group || '–'}
                      {d.tlsVersion ? ` (${d.tlsVersion})` : ''}
                    </td>
                    <td className="px-3 py-2 tabular-nums">{date.format(new Date(d.lastSeen))}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="text-xs text-[var(--db-text-muted)]">{t.encDestinationsHint}</p>
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.encPolicy}</h3>
        <p className="text-sm">{t.encPolicyBody}</p>
        {setPolicy.error ? <ErrorNote error={setPolicy.error} /> : null}
        <ul className="divide-y divide-[var(--db-border-subtle)] rounded-xl border border-[var(--db-border)]">
          {classes.map((c) => (
            <li key={c.class} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={c.requireHybrid}
                  disabled={c.locked || setPolicy.isPending}
                  onChange={(e) =>
                    setPolicy.mutate({ class: c.class, requireHybrid: e.target.checked })
                  }
                />
                <span>{fill(t.encRequireFor, { class: label(c.class) })}</span>
              </label>
              {c.locked ? (
                <span className="text-xs text-[var(--db-text-muted)]">
                  {fill(t.encSetByEnvironment, { name: c.setting })}
                </span>
              ) : null}
            </li>
          ))}
        </ul>
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.encSigning}</h3>
        {signing.available ? (
          <p className="text-sm">
            {fill(t.encSigningBody, { algorithms: signing.algorithms.join(' + ') })}{' '}
            <code className="font-mono text-xs">{signing.keyId}</code>
          </p>
        ) : (
          <p className="text-sm text-[var(--db-text-muted)]">{t.encSigningNone}</p>
        )}
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'encryption',
  label: 'encryptionSection',
  icon: LockKeyhole,
  order: 87,
  Component: EncryptionSection,
}
