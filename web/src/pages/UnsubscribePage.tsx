import { Link } from '@tanstack/react-router'
import { useUnsubscribe } from '../lib/api/notifications'
import { useI18n } from '../lib/i18n'

const button =
  'inline-flex items-center justify-center rounded-lg px-3 py-1.5 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

/**
 * Where the unsubscribe link of a notification e-mail leads. It works without signing in, and
 * changes nothing until the button is pressed, so a mail scanner that follows links does not
 * unsubscribe anyone.
 */
export function UnsubscribePage({ token }: { token: string }) {
  const { t } = useI18n()
  const unsubscribe = useUnsubscribe()
  const invalid = unsubscribe.error !== null

  return (
    <main className="flex h-full items-center justify-center bg-[var(--db-bg)] p-4 text-[var(--db-text)]">
      <section className="w-full max-w-md rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-6 shadow-sm">
        <h1 className="mb-2 text-lg font-semibold tracking-tight">{t.unsubscribeTitle}</h1>
        {unsubscribe.isSuccess ? (
          <p role="status" className="text-sm">
            {t.unsubscribeDone}
          </p>
        ) : invalid ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {t.unsubscribeInvalid}
          </p>
        ) : (
          <>
            <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.unsubscribeBody}</p>
            <div className="flex flex-wrap gap-2">
              <button
                type="button"
                disabled={unsubscribe.isPending}
                onClick={() => unsubscribe.mutate({ token, all: false })}
                className={`${button} bg-[var(--db-accent)] text-[var(--db-accent-text)] hover:opacity-90`}
              >
                {t.unsubscribeThese}
              </button>
              <button
                type="button"
                disabled={unsubscribe.isPending}
                onClick={() => unsubscribe.mutate({ token, all: true })}
                className={`${button} border border-[var(--db-border)] hover:bg-[var(--db-surface-hover)]`}
              >
                {t.unsubscribeAll}
              </button>
            </div>
          </>
        )}
        <Link
          to="/"
          className="mt-6 inline-block text-sm font-medium text-[var(--db-accent)] hover:underline"
        >
          {t.unsubscribeOpenApp}
        </Link>
      </section>
    </main>
  )
}
