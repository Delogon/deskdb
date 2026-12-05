import { Link } from '@tanstack/react-router'
import { HardDrive } from 'lucide-react'
import { useI18n } from '../lib/i18n'
import { useReadOnly } from '../lib/readOnly'

/**
 * Says why nothing can be saved while the server's disk is almost full
 * (read-only mode, M5-S08). It appears when the server refuses a change with
 * the read-only problem type and goes away with the next change that works.
 * Admins get a link to the Disk section.
 */
export function ReadOnlyBanner({ isAdmin }: { isAdmin: boolean }) {
  const { t } = useI18n()
  const readOnly = useReadOnly()
  if (!readOnly) return null
  return (
    <section
      role="alert"
      aria-label={t.readOnlyBannerLabel}
      className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2 text-sm text-[var(--db-danger)]"
    >
      <HardDrive aria-hidden="true" className="h-4 w-4 shrink-0" />
      <span className="min-w-0 flex-1">
        <strong className="font-medium">{t.readOnlyBannerTitle}</strong> {t.readOnlyBannerBody}
      </span>
      {isAdmin ? (
        <Link
          to="/admin/$section"
          params={{ section: 'disk' }}
          className="font-medium underline underline-offset-2 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
        >
          {t.readOnlyBannerFix}
        </Link>
      ) : null}
    </section>
  )
}
