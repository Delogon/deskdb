import { Link } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { resetTokenFromLocation, useResetPassword } from '../lib/api/admin'
import { describe as describeError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'
import { passwordProblem } from '../lib/passwordProblem'

/**
 * Where the link in a password-reset e-mail lands. The token is in the
 * address fragment, so it never reaches a server log.
 */
export function ResetPasswordPage() {
  const { t } = useI18n()
  const reset = useResetPassword()
  const [token] = useState(() => resetTokenFromLocation())
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const passwordId = useId()
  const confirmId = useId()
  const mismatch = confirm !== '' && confirm !== password

  useEffect(() => {
    document.title = `${t.resetTitle} | ${t.appName}`
  }, [t])

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (mismatch) return
    reset.mutate({ token, password })
  }

  const inputClass =
    'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-md rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <h1 className="text-xl font-semibold tracking-tight">{t.resetTitle}</h1>
        </div>
        {!token ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {t.resetNoToken}
          </p>
        ) : reset.isSuccess ? (
          <p role="status" className="text-sm">
            {t.resetDone}
          </p>
        ) : (
          <form onSubmit={submit} className="space-y-4">
            {reset.error ? (
              <div
                role="alert"
                className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
              >
                {passwordProblem(reset.error, t) ?? describeError(reset.error)}
              </div>
            ) : null}
            <div>
              <label htmlFor={passwordId} className="mb-1.5 block text-sm font-medium">
                {t.resetNewPassword}
              </label>
              <input
                id={passwordId}
                type="password"
                required
                minLength={12}
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor={confirmId} className="mb-1.5 block text-sm font-medium">
                {t.resetConfirmPassword}
              </label>
              <input
                id={confirmId}
                type="password"
                required
                autoComplete="new-password"
                value={confirm}
                onChange={(e) => setConfirm(e.target.value)}
                aria-invalid={mismatch}
                className={inputClass}
              />
              {mismatch ? (
                <p role="alert" className="mt-1 text-xs text-[var(--db-danger)]">
                  {t.resetMismatch}
                </p>
              ) : null}
            </div>
            <button
              type="submit"
              disabled={reset.isPending || mismatch}
              className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.resetSubmit}
            </button>
          </form>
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
