import { Link } from '@tanstack/react-router'
import { TriangleAlert } from 'lucide-react'
import {
  type AlertView,
  unacknowledged,
  useAcknowledgeAlert,
  useAdminAlerts,
} from '../lib/api/adminAlerts'
import { fill, useI18n } from '../lib/i18n'

/** The admin section a path such as /admin/backups opens, if it is one. */
export function adminSectionOf(path: string | undefined): string | undefined {
  const m = path?.match(/^\/admin\/([a-z0-9-]+)$/)
  return m?.[1]
}

/**
 * What the banner says. The scorecard alert only counts its failing checks, so
 * the banner names the first one, from the list the alert carries, and counts
 * the rest. Any other alert shows its own title.
 */
export function alertHeadline(
  alert: AlertView,
  locale: string,
  t: { alertsFailingCheck: string; alertsFailingChecks: string },
): string {
  if (alert.key !== 'scorecard.failing') return alert.title
  const args = (alert.args ?? {}) as Record<string, unknown>
  const items = args[locale === 'de' ? 'items_de' : 'items'] ?? args.items
  const lines = typeof items === 'string' ? items.split('\n').filter((line) => line.trim()) : []
  const first = lines[0]
    ?.replace(/^[*-]\s+/, '')
    .split(': ')[0]
    ?.trim()
  if (!first) return alert.title
  return lines.length > 1
    ? fill(t.alertsFailingChecks, { name: first, count: lines.length - 1 })
    : fill(t.alertsFailingCheck, { name: first })
}

function Fix({ alert }: { alert: AlertView }) {
  const { t } = useI18n()
  const section = adminSectionOf(alert.path)
  const cls =
    'font-medium underline underline-offset-2 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
  if (section) {
    return (
      <Link to="/admin/$section" params={{ section }} className={cls}>
        {t.alertsFix}
      </Link>
    )
  }
  return alert.path ? (
    <a href={alert.path} className={cls}>
      {t.alertsFix}
    </a>
  ) : null
}

/**
 * The open alerts of the instance, for instance admins, above every page of
 * the app: what is wrong, a link to the fix and a way to acknowledge it. The
 * list is refreshed by the realtime push (see useInboxRealtime), so a new
 * alert appears without a reload.
 */
export function AlertBanner({ isAdmin }: { isAdmin: boolean }) {
  const { t, locale } = useI18n()
  const alerts = useAdminAlerts(isAdmin)
  const acknowledge = useAcknowledgeAlert()
  if (!isAdmin) return null
  const open = unacknowledged(alerts.data)
  if (open.length === 0) return null

  return (
    <section aria-label={t.alertsBannerLabel} className="shrink-0">
      {open.map((alert) => (
        <div
          key={alert.id}
          role={alert.severity === 'critical' ? 'alert' : 'status'}
          className={`flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3.5 py-2 text-sm ${
            alert.severity === 'critical'
              ? 'border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] text-[var(--db-danger)]'
              : 'border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text)]'
          }`}
        >
          <TriangleAlert aria-hidden="true" className="h-4 w-4 shrink-0" />
          <span className="min-w-0 flex-1 font-medium">{alertHeadline(alert, locale, t)}</span>
          <Fix alert={alert} />
          <button
            type="button"
            className="rounded-md border border-current/30 px-2 py-0.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
            disabled={acknowledge.isPending}
            onClick={() => acknowledge.mutate(alert.id)}
          >
            {t.alertsAcknowledge}
          </button>
        </div>
      ))}
    </section>
  )
}
