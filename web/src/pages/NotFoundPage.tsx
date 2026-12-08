import { Link } from '@tanstack/react-router'
import { useI18n } from '../lib/i18n'

/**
 * What an address that matches no page shows: a heading, a sentence and a
 * way back to the start page. It stands alone, in the app's colours, so it
 * looks the same signed in or out.
 */
export function NotFoundPage() {
  const { t } = useI18n()
  return (
    <main className="flex h-full items-center justify-center bg-[var(--db-bg)] p-4 text-[var(--db-text)]">
      <section className="w-full max-w-md rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-6 shadow-sm">
        <h1 className="mb-2 text-lg font-semibold tracking-tight">{t.notFoundTitle}</h1>
        <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.notFoundBody}</p>
        <Link
          to="/"
          className="inline-flex min-h-11 items-center justify-center rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          {t.notFoundHome}
        </Link>
      </section>
    </main>
  )
}
