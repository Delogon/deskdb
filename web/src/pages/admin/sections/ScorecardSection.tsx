import { Link } from '@tanstack/react-router'
import { CircleAlert, CircleCheck, CircleMinus, ClipboardCheck, TriangleAlert } from 'lucide-react'
import { useState } from 'react'
import { RecoveryKit } from '../../../components/RecoveryKit'
import {
  type ScorecardRow,
  useAdminScorecard,
  useStartCollationReindex,
  useUpdateScorecardSettings,
} from '../../../lib/api/adminScorecard'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote } from '../shared'

const statusLabels: Record<ScorecardRow['status'], keyof Messages> = {
  pass: 'scStatusPass',
  warning: 'scStatusWarning',
  failing: 'scStatusFailing',
  skipped: 'scStatusSkipped',
}

const statusStyle: Record<ScorecardRow['status'], { color: string; Icon: typeof CircleCheck }> = {
  pass: { color: 'text-[var(--db-success)]', Icon: CircleCheck },
  warning: { color: 'text-[var(--db-warning)]', Icon: TriangleAlert },
  failing: { color: 'text-[var(--db-danger)]', Icon: CircleAlert },
  skipped: { color: 'text-[var(--db-text-muted)]', Icon: CircleMinus },
}

// The admin sections a check can point to, as the label of each.
const sectionLabels: Record<string, keyof Messages> = {
  users: 'adminSectionUsers',
  workspaces: 'adminSectionWorkspaces',
  registration: 'adminSectionRegistration',
  quotas: 'adminSectionQuotas',
  backups: 'backupsSection',
  jobs: 'opsSectionJobs',
  email: 'opsSectionEmail',
  storage: 'opsSectionStorage',
  system: 'opsSectionSystem',
  encryption: 'encryptionSection',
  alerts: 'alertsSection',
  'table-health': 'healthAdminSection',
}

/** The translation of a check's title or reason, or what the server sent (a check a module added). */
function lookup(t: Messages, prefix: 'scTitle_' | 'scWhy_', row: ScorecardRow, fallback: string) {
  const key = `${prefix}${row.id}` as keyof Messages
  return t[key] ?? fallback
}

/** One row per check: status, why it matters and where to fix it. */
export function ScorecardSection() {
  const { t } = useI18n()
  const card = useAdminScorecard()
  const update = useUpdateScorecardSettings()
  const reindex = useStartCollationReindex()
  const [kitOpen, setKitOpen] = useState(false)
  const [showDone, setShowDone] = useState(false)

  if (card.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (card.error || !card.data) return <ErrorNote error={card.error} />
  const report = card.data
  const sum = report.summary

  const rank = { failing: 0, warning: 1, pass: 2, skipped: 3 } as const
  const sorted = [...report.checks].sort((a, b) => rank[a.status] - rank[b.status])
  // A skipped check that offers an action (turning update checks on) stays in view.
  const isOpen = (r: ScorecardRow) =>
    r.status === 'failing' || r.status === 'warning' || (r.status === 'skipped' && r.fix.action)
  const open = sorted.filter(isOpen)
  const done = sorted.filter((r) => !isOpen(r))

  const actionFor = (row: ScorecardRow) => {
    const failedToPass = row.status === 'pass'
    if (row.fix.action === 'download_recovery_kit' && !failedToPass && !kitOpen) {
      return (
        <button type="button" className={buttonClass} onClick={() => setKitOpen(true)}>
          {t.scKitSave}
        </button>
      )
    }
    if (row.fix.action === 'enable_update_check' && !failedToPass && !report.updateCheck) {
      return (
        <button
          type="button"
          className={buttonClass}
          disabled={update.isPending}
          onClick={() => update.mutate({ updateCheck: true })}
        >
          {t.scEnableUpdates}
        </button>
      )
    }
    if (row.fix.action === 'reindex_collation' && !failedToPass) {
      return (
        <button
          type="button"
          className={buttonClass}
          disabled={reindex.isPending || reindex.isSuccess}
          onClick={() => reindex.mutate()}
        >
          {reindex.isSuccess ? t.scReindexStarted : t.scReindex}
        </button>
      )
    }
    return null
  }

  return (
    <div className="space-y-5">
      <p className="max-w-2xl text-sm text-[var(--db-text-muted)]">{t.scIntro}</p>
      <ErrorNote error={update.error} />
      <ErrorNote error={reindex.error} />
      <p role="status" className="text-sm font-medium">
        {fill(t.scSummary, {
          pass: sum.pass,
          warning: sum.warning,
          failing: sum.failing,
          skipped: sum.skipped,
        })}
      </p>
      <ul
        aria-label={t.scTable}
        className="divide-y divide-[var(--db-border-subtle)] rounded-xl border border-[var(--db-border)]"
      >
        {[...open, ...(showDone ? done : [])].map((row) => {
          const { color, Icon } = statusStyle[row.status]
          const sectionKey = row.fix.section ? sectionLabels[row.fix.section] : undefined
          const action = actionFor(row)
          return (
            <li key={row.id} data-status={row.status} className="flex gap-3 px-4 py-3">
              <span className={`mt-0.5 shrink-0 ${color}`}>
                <Icon aria-hidden="true" className="h-5 w-5" />
                <span className="sr-only">{t[statusLabels[row.status]]}</span>
              </span>
              <div className="min-w-0 flex-1 space-y-1">
                <h3 className="text-sm font-semibold">{lookup(t, 'scTitle_', row, row.title)}</h3>
                <p className="text-sm break-words">{row.detail}</p>
                {row.status !== 'pass' ? (
                  <p className="text-xs text-[var(--db-text-muted)]">
                    <span className="font-medium">{t.scWhy}: </span>
                    {lookup(t, 'scWhy_', row, row.why)}
                  </p>
                ) : null}
                {row.status === 'warning' || row.status === 'failing' || action ? (
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-2 pt-1 text-sm">
                    {row.fix.section && sectionKey ? (
                      <Link
                        to="/admin/$section"
                        params={{ section: row.fix.section }}
                        className="text-[var(--db-accent)] underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                      >
                        {fill(t.scFixOpen, { section: t[sectionKey] })}
                      </Link>
                    ) : null}
                    {row.fix.setting ? (
                      <span className="text-xs text-[var(--db-text-muted)]">
                        {t.scFixSetting}: <code className="font-mono">{row.fix.setting}</code>
                      </span>
                    ) : null}
                    {action}
                  </div>
                ) : null}
              </div>
            </li>
          )
        })}
      </ul>

      {done.length > 0 ? (
        <button
          type="button"
          className={buttonClass}
          aria-expanded={showDone}
          onClick={() => setShowDone((v) => !v)}
        >
          {fill(t.scShowDone, { count: done.length })}
        </button>
      ) : null}

      {kitOpen ? (
        <section aria-label={t.scKitTitle} className="max-w-2xl space-y-3">
          <h3 className="text-sm font-semibold">{t.scKitTitle}</h3>
          <RecoveryKit
            onConfirmed={() => {
              setKitOpen(false)
              void card.refetch()
            }}
          />
        </section>
      ) : null}

      <section className="max-w-2xl space-y-2">
        <p className="text-xs text-[var(--db-text-muted)]">{t.scUpdatesHint}</p>
        {report.updateCheck ? (
          <button
            type="button"
            className={buttonClass}
            disabled={update.isPending}
            onClick={() => update.mutate({ updateCheck: false })}
          >
            {t.scDisableUpdates}
          </button>
        ) : null}
        <button type="button" className={buttonClass} onClick={() => card.refetch()}>
          {t.scRefresh}
        </button>
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'scorecard',
  label: 'scSection',
  icon: ClipboardCheck,
  order: 5, // the landing section: before the built-in ones (10..40)
  Component: ScorecardSection,
}
