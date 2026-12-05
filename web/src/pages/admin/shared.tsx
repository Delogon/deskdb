import { useState } from 'react'
import { ReauthPrompt } from '../../components/ReauthPrompt'
import { ADMIN_PAGE_SIZE } from '../../lib/api/admin'
import { describe as describeError, needsReauthentication } from '../../lib/api/errors'
import { fill, useI18n } from '../../lib/i18n'

export const inputClass =
  'rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'
export const buttonClass =
  'rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 text-sm font-medium text-[var(--db-text)] transition hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
export const primaryButtonClass =
  'rounded-lg bg-[var(--db-accent)] px-3.5 py-1.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * A refused or failed request, in words. A request the server refused because
 * the sign-in is not recent (M5-S11) shows the confirmation instead, and runs
 * onRetry once the person confirmed who they are.
 */
export function ErrorNote({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  const [cancelled, setCancelled] = useState<unknown>(null)
  if (!error) return null
  if (onRetry && needsReauthentication(error) && cancelled !== error) {
    return <ReauthPrompt onDone={onRetry} onCancel={() => setCancelled(error)} />
  }
  return (
    <div
      role="alert"
      className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
    >
      {describeError(error)}
    </div>
  )
}

/** Previous and next for a list the server pages by offset. */
export function Pager({
  offset,
  total,
  onChange,
}: {
  offset: number
  total: number
  onChange: (offset: number) => void
}) {
  const { t } = useI18n()
  if (total <= ADMIN_PAGE_SIZE) return null
  const from = Math.min(offset + 1, total)
  const to = Math.min(offset + ADMIN_PAGE_SIZE, total)
  return (
    <nav aria-label={t.adminPager} className="mt-3 flex items-center justify-between gap-3 text-sm">
      <span className="text-[var(--db-text-muted)]">
        {fill(t.adminPageRange, { from, to, total })}
      </span>
      <span className="flex gap-2">
        <button
          type="button"
          className={buttonClass}
          disabled={offset <= 0}
          onClick={() => onChange(Math.max(0, offset - ADMIN_PAGE_SIZE))}
        >
          {t.adminPrevious}
        </button>
        <button
          type="button"
          className={buttonClass}
          disabled={offset + ADMIN_PAGE_SIZE >= total}
          onClick={() => onChange(offset + ADMIN_PAGE_SIZE)}
        >
          {t.adminNext}
        </button>
      </span>
    </nav>
  )
}

/** A size in bytes the way a person reads it. */
export function formatBytes(n: number, locale: string): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB', 'PB']
  let value = n / 1024
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${new Intl.NumberFormat(locale, { maximumFractionDigits: 1 }).format(value)} ${units[i]}`
}
