import { useA11y } from '../../lib/a11y'
import { useI18n } from '../../lib/i18n'

/** Offers the screen reader table to someone whose browser looks like it needs it. */
export function ScreenReaderOffer() {
  const { t } = useI18n()
  const { setScreenReaderMode, dismissOffer } = useA11y()
  return (
    <section
      aria-label={t.a11yScreenReaderMode}
      className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-accent-soft)] px-4 py-2 text-xs"
    >
      <span>{t.a11yScreenReaderModeHint}</span>
      <span className="flex gap-2">
        <button
          type="button"
          onClick={() => setScreenReaderMode(true)}
          className="min-h-6 rounded-md bg-[var(--db-accent)] px-3 py-1 font-medium text-[var(--db-accent-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          {t.a11yScreenReaderSwitch}
        </button>
        <button
          type="button"
          onClick={dismissOffer}
          className="min-h-6 rounded-md border border-[var(--db-control-border)] px-3 py-1 font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          {t.close}
        </button>
      </span>
    </section>
  )
}

/** Says an optimistic save failed, and offers to try again or take the edit back. */
export function SaveFailureBanner({
  message,
  onRetry,
  onRevert,
}: {
  message: string
  onRetry: () => void
  onRevert: () => void
}) {
  const { t } = useI18n()
  return (
    <div
      role="alert"
      className="flex items-center justify-between gap-3 border-b border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-2 text-xs text-[var(--db-danger)]"
    >
      <span>
        {t.saveFailed}: {message}
      </span>
      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={onRetry}
          className="rounded border border-[var(--db-danger)]/40 px-2 py-0.5 font-medium hover:bg-[var(--db-danger)]/10 focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
        >
          {t.retry}
        </button>
        <button
          type="button"
          onClick={onRevert}
          className="underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
        >
          {t.gridRevert}
        </button>
      </div>
    </div>
  )
}
