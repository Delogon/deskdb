import { Link } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { useEffect, useState } from 'react'
import { resetTokenFromLocation, useVerifySignUp } from '../lib/api/admin'
import { describe as describeError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'

/**
 * Where the link in a sign-up confirmation e-mail lands. The token is in the
 * address fragment, so it never reaches a server log. The account is opened
 * by a button, not by opening the page, so a mail scanner that fetches the
 * link does not confirm anything.
 */
export function VerifySignUpPage() {
  const { t } = useI18n()
  const verify = useVerifySignUp()
  const [token] = useState(() => resetTokenFromLocation())

  useEffect(() => {
    document.title = `${t.verifySignUpTitle} | ${t.appName}`
  }, [t])

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-md rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <h1 className="text-xl font-semibold tracking-tight">{t.verifySignUpTitle}</h1>
        </div>
        {!token ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {t.resetNoToken}
          </p>
        ) : verify.isSuccess ? (
          <p role="status" className="text-sm">
            {t.verifySignUpDone}
          </p>
        ) : (
          <div className="space-y-4">
            {verify.error ? (
              <div
                role="alert"
                className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
              >
                {describeError(verify.error)}
              </div>
            ) : null}
            <p className="text-sm text-[var(--db-text-muted)]">{t.verifySignUpIntro}</p>
            <button
              type="button"
              disabled={verify.isPending}
              onClick={() => verify.mutate(token)}
              className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.verifySignUpSubmit}
            </button>
          </div>
        )}
        <p className="mt-5 text-center text-sm">
          <Link
            to="/sign-in"
            className="text-[var(--db-accent)] underline-offset-2 hover:underline"
          >
            {t.signIn}
          </Link>
        </p>
      </div>
    </main>
  )
}
