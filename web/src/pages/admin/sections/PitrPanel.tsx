import { useState } from 'react'
import {
  type PitrBaseBackup,
  type PitrStatus,
  restoreCommandFor,
  usePitrStatus,
} from '../../../lib/api/adminPitr'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import { ErrorNote, formatBytes, inputClass } from '../shared'

const th = 'px-3 py-2 font-medium'

const triggerLabels: Record<PitrBaseBackup['trigger'], keyof Messages> = {
  weekly: 'pitrTriggerWeekly',
  first: 'pitrTriggerFirst',
  after_gap: 'pitrTriggerAfterGap',
  after_restore: 'pitrTriggerAfterRestore',
  local_cap: 'pitrTriggerLocalCap',
  manual: 'pitrTriggerManual',
  new_target: 'pitrTriggerNewTarget',
  key_rotated: 'pitrTriggerKeyRotated',
}

const statusLabels: Record<PitrBaseBackup['status'], keyof Messages> = {
  running: 'pitrBaseRunning',
  done: 'pitrBaseDone',
  failed: 'pitrBaseFailed',
  skipped: 'pitrBaseSkipped',
  pruned: 'pitrBasePruned',
}

/** "3 min", "2 h 5 min": the archive lag. */
function duration(seconds: number, t: Messages): string {
  const m = Math.round(seconds / 60)
  if (m < 1) return t.pitrLagNone
  if (m < 60) return fill(t.pitrMinutes, { n: String(m) })
  return fill(t.pitrHours, { h: String(Math.floor(m / 60)), m: String(m % 60) })
}

/** Point-in-time recovery: the window, the lag, base backups, gaps, the restore command (M5-S12). */
export function PitrPanel() {
  const { t } = useI18n()
  const status = usePitrStatus()
  return (
    <section className="space-y-3" aria-labelledby="pitr-heading">
      <h3 id="pitr-heading" className="text-sm font-semibold">
        {t.pitrTitle}
      </h3>
      {status.isPending ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : status.error || !status.data ? (
        <ErrorNote error={status.error} />
      ) : (
        <PitrBody status={status.data} />
      )}
    </section>
  )
}

function PitrBody({ status }: { status: PitrStatus }) {
  const { t, locale } = useI18n()
  const [at, setAt] = useState('')
  const when = (iso?: string) => (iso ? new Date(iso).toLocaleString(locale) : '–')
  const muted = 'text-sm text-[var(--db-text-muted)]'

  if (status.mode === 'off') return <p className={`max-w-2xl ${muted}`}>{t.pitrOff}</p>
  if (status.mode === 'external') {
    return (
      <p className={`max-w-2xl ${muted}`}>
        {fill(t.pitrExternal, {
          mode: status.archiver.archiveMode,
          count: String(status.archiver.archivedCount),
        })}
      </p>
    )
  }

  const notes: { key: string; text: string; danger?: boolean }[] = []
  if (status.openGap) {
    notes.push({
      key: 'gap',
      text: fill(t.pitrGapOpen, {
        from: when(status.openGap.unrecoverableFrom),
        reason: status.openGap.reason,
      }),
    })
  }
  if (status.paused) {
    notes.push({ key: 'paused', text: fill(t.pitrPaused, { reason: status.pauseReason ?? '' }) })
  }
  if (status.lastError) {
    notes.push({ key: 'error', text: fill(t.pitrError, { error: status.lastError }), danger: true })
  }
  if (!status.replication) notes.push({ key: 'repl', text: t.pitrNoReplication })
  if (status.localOnly) notes.push({ key: 'local', text: t.pitrLocalOnly })
  if (status.encryption === 'none') notes.push({ key: 'plain', text: t.pitrPlain })

  // A datetime-local value is the browser's local time; the command wants UTC.
  const utc = at
    ? new Date(at)
        .toISOString()
        .replace('T', ' ')
        .replace(/\.\d+Z$/, '')
    : ''

  return (
    <div className="space-y-4">
      <p className={`max-w-2xl ${muted}`}>{t.pitrHint}</p>
      <dl className="grid max-w-2xl grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
        <dt className="text-[var(--db-text-muted)]">{t.pitrWindow}</dt>
        <dd>
          {status.window
            ? fill(t.pitrWindowRange, {
                from: when(status.window.from),
                to: when(status.window.to),
              })
            : t.pitrWindowNone}
          {status.ranges.length > 1 ? (
            <span className="block text-xs text-[var(--db-text-muted)]">
              {fill(t.pitrRanges, { n: String(status.ranges.length) })}
            </span>
          ) : null}
        </dd>
        <dt className="text-[var(--db-text-muted)]">{t.pitrLag}</dt>
        <dd>
          {duration(status.archiveLagSeconds, t)}{' '}
          <span className="text-xs text-[var(--db-text-muted)]">
            {fill(t.pitrSpool, {
              files: String(status.spoolFiles),
              size: formatBytes(status.spoolBytes, locale),
              cap: formatBytes(status.spoolCapBytes, locale),
            })}
          </span>
        </dd>
        <dt className="text-[var(--db-text-muted)]">{t.pitrLastShipped}</dt>
        <dd>{when(status.lastShippedAt)}</dd>
        <dt className="text-[var(--db-text-muted)]">{t.pitrLastBase}</dt>
        <dd>{when(status.lastBaseBackup?.finishedAt)}</dd>
        <dt className="text-[var(--db-text-muted)]">{t.pitrTargets}</dt>
        <dd>
          {status.targets.length ? (
            <ul>
              {status.targets.map((tg) => (
                <li key={tg.key}>
                  {tg.label}{' '}
                  <span className="text-xs text-[var(--db-text-muted)]">
                    {tg.window
                      ? fill(tg.current ? t.pitrTargetReaches : t.pitrTargetBehind, {
                          from: when(tg.window.from),
                          to: when(tg.window.to),
                        })
                      : t.pitrTargetNoBase}
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            '–'
          )}
        </dd>
      </dl>
      {notes.length ? (
        <ul className="max-w-2xl space-y-1">
          {notes.map((n) => (
            <li
              key={n.key}
              className={`rounded-lg border px-3 py-2 text-sm ${n.danger ? 'border-[var(--db-danger)]/30 text-[var(--db-danger)]' : 'border-[var(--db-border)]'}`}
            >
              {n.text}
            </li>
          ))}
        </ul>
      ) : null}

      {status.baseBackups.length ? (
        <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">{t.pitrBaseBackups}</caption>
            <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
              <tr>
                <th scope="col" className={th}>
                  {t.pitrColEnded}
                </th>
                <th scope="col" className={th}>
                  {t.pitrColTrigger}
                </th>
                <th scope="col" className={th}>
                  {t.pitrColStatus}
                </th>
                <th scope="col" className={th}>
                  {t.pitrColSize}
                </th>
              </tr>
            </thead>
            <tbody>
              {status.baseBackups.map((b) => (
                <tr key={b.id} className="border-t border-[var(--db-border-subtle)]">
                  <td className="px-3 py-2">{when(b.finishedAt ?? b.startedAt)}</td>
                  <td className="px-3 py-2">{t[triggerLabels[b.trigger]]}</td>
                  <td className="px-3 py-2">
                    {t[statusLabels[b.status]]}
                    {b.verify === 'failed' ? ` · ${t.pitrVerifyFailed}` : ''}
                    {b.reason || b.verifyError ? (
                      <span className="block text-xs text-[var(--db-text-muted)]">
                        {b.verifyError || b.reason}
                      </span>
                    ) : null}
                  </td>
                  <td className="px-3 py-2 tabular-nums">
                    {b.sizeBytes != null ? formatBytes(b.sizeBytes, locale) : '–'}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}

      <div className="max-w-2xl space-y-2">
        <h4 className="text-sm font-medium">{t.pitrRestoreTitle}</h4>
        <p className={muted}>{t.pitrRestoreHint}</p>
        <label className="flex flex-wrap items-center gap-2 text-sm">
          <span>{t.pitrRestoreAt}</span>
          <input
            type="datetime-local"
            step="1"
            className={`${inputClass} w-auto`}
            value={at}
            onChange={(e) => setAt(e.target.value)}
          />
          {utc ? (
            <span className="text-xs text-[var(--db-text-muted)]">
              {fill(t.pitrUtc, { time: utc })}
            </span>
          ) : null}
        </label>
        <pre className="overflow-x-auto rounded-lg bg-[var(--db-surface)] p-3 text-xs">
          {restoreCommandFor(status.restoreCommand, utc)}
        </pre>
      </div>
    </div>
  )
}
