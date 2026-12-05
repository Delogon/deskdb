import { HardDrive } from 'lucide-react'
import { useState } from 'react'
import { type DiskStatus, useAdminDisk, useReleaseBallast } from '../../../lib/api/adminDisk'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, formatBytes } from '../shared'

const th = 'px-3 py-2 font-medium'

const levelLabels: Record<DiskStatus['level'], keyof Messages> = {
  ok: 'diskLevelOk',
  warning: 'diskLevelWarning',
  critical: 'diskLevelCritical',
}

const volumeLabels: Record<string, keyof Messages> = {
  data: 'diskVolumeData',
  attachments: 'diskVolumeAttachments',
  database: 'diskVolumeDatabase',
}

const recoverySteps: (keyof Messages)[] = [
  'diskStep1',
  'diskStep2',
  'diskStep3',
  'diskStep4',
  'diskStep5',
]

/** Free space, read-only mode and the ballast file (M5-S08). */
export function DiskSection() {
  const { t, locale } = useI18n()
  const disk = useAdminDisk()
  const release = useReleaseBallast()
  const [confirming, setConfirming] = useState(false)
  if (disk.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (disk.error || !disk.data) return <ErrorNote error={disk.error} />
  const status = disk.data
  const bytes = (n: number) => formatBytes(n, locale)
  const volumes = status.volumes ?? []
  const ballast = status.ballast
  const showSteps = status.readOnly || status.level !== 'ok' || release.isSuccess

  return (
    <div className="space-y-6">
      {status.enabled ? null : (
        <p className="rounded-lg border border-[var(--db-border)] px-3.5 py-3 text-sm">
          {t.diskOff}
        </p>
      )}
      {status.readOnly ? (
        <p
          role="alert"
          className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-3 text-sm text-[var(--db-danger)]"
        >
          <strong className="font-medium">{t.readOnlyBannerTitle}</strong> {t.readOnlyBannerBody}
        </p>
      ) : null}

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.diskVolumes}</h3>
        {volumes.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.diskNoVolumes}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.diskVolumes}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.diskColWhat}
                  </th>
                  <th scope="col" className={th}>
                    {t.diskColFree}
                  </th>
                  <th scope="col" className={th}>
                    {t.diskColWarning}
                  </th>
                  <th scope="col" className={th}>
                    {t.diskColCritical}
                  </th>
                  <th scope="col" className={th}>
                    {t.diskColState}
                  </th>
                </tr>
              </thead>
              <tbody>
                {volumes.map((v) => (
                  <tr key={v.path} className="border-t border-[var(--db-border-subtle)]">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {(v.names ?? [])
                        .map((n) => (volumeLabels[n] ? t[volumeLabels[n]] : n))
                        .join(', ')}
                      <span className="block font-mono text-xs font-normal text-[var(--db-text-muted)]">
                        {v.path}
                      </span>
                    </th>
                    <td className="px-3 py-2 tabular-nums">
                      {fill(t.diskFreeOf, { free: bytes(v.freeBytes), total: bytes(v.totalBytes) })}
                    </td>
                    <td className="px-3 py-2 tabular-nums">{bytes(v.warningBytes)}</td>
                    <td className="px-3 py-2 tabular-nums">{bytes(v.criticalBytes)}</td>
                    <td className="px-3 py-2">{t[levelLabels[v.level]]}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="text-xs text-[var(--db-text-muted)]">{t.diskLinesHint}</p>
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.diskBallast}</h3>
        <p className="text-sm">
          {ballast.exists
            ? fill(t.diskBallastExists, { size: bytes(ballast.bytes) })
            : ballast.enabled
              ? t.diskBallastMissing
              : t.diskBallastOff}
        </p>
        <p className="text-xs text-[var(--db-text-muted)]">{t.diskBallastHint}</p>
        {ballast.exists ? (
          confirming ? (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <span>{t.diskReleaseConfirm}</span>
              <button
                type="button"
                className="rounded-md bg-[var(--db-danger)] px-3 py-1.5 text-sm font-medium text-white focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
                disabled={release.isPending}
                onClick={() => release.mutate(undefined, { onSettled: () => setConfirming(false) })}
              >
                {t.diskRelease}
              </button>
              <button
                type="button"
                className="rounded-md border border-[var(--db-border)] px-3 py-1.5 text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                onClick={() => setConfirming(false)}
              >
                {t.cancel}
              </button>
            </div>
          ) : (
            <button
              type="button"
              className="rounded-md border border-[var(--db-border)] px-3 py-1.5 text-sm font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              onClick={() => setConfirming(true)}
            >
              {t.diskRelease}
            </button>
          )
        ) : null}
        {release.error ? <ErrorNote error={release.error} /> : null}
        {release.data?.released ? (
          <p role="status" className="text-sm">
            {fill(t.diskReleased, { size: bytes(release.data.freedBytes) })}
          </p>
        ) : null}
      </section>

      {showSteps ? (
        <section className="space-y-2">
          <h3 className="text-sm font-semibold">{t.diskStepsTitle}</h3>
          <ol className="list-decimal space-y-1 pl-5 text-sm">
            {recoverySteps.map((key) => (
              <li key={key}>{t[key]}</li>
            ))}
          </ol>
          <p className="text-sm">
            {t.diskCommand} <code className="font-mono">{status.recoveryCommand}</code>
          </p>
        </section>
      ) : null}
    </div>
  )
}

export const section: AdminSection = {
  id: 'disk',
  label: 'diskSection',
  icon: HardDrive,
  order: 85,
  Component: DiskSection,
}
