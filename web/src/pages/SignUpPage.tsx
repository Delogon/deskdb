import { Link } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { useRegistration, useSignUp } from '../lib/api/admin'
import { describe as describeError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'
import { passwordProblem } from '../lib/passwordProblem'

const inputClass =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/**
 * Asks for an account with a password while the admin has opened registration.
 * The account exists only after the person confirms the address with the link
 * mailed to it.
 */
export function SignUpPage() {
  const { t, locale } = useI18n()
  const registration = useRegistration()
  const signUp = useSignUp()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const nameId = useId()
  const emailId = useId()
  const passwordId = useId()

  useEffect(() => {
    document.title = `${t.signUpTitle} | ${t.appName}`
  }, [t])

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await signUp.mutateAsync({ name: name.trim(), email: email.trim(), password, lang: locale })
    } catch {
      // The error is shown from the mutation's state.
    }
  }

  const open = registration.data?.passwordSignUp

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-md rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <h1 className="text-xl font-semibold tracking-tight">{t.signUpTitle}</h1>
        </div>
        {registration.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
        ) : signUp.isSuccess ? (
          <p role="status" className="text-sm">
            {t.signUpCheckMail.replace('{email}', email.trim())}
          </p>
        ) : !open ? (
          <p role="status" className="text-sm text-[var(--db-text-muted)]">
            {registration.data?.mode === 'open' ? t.signUpNeedsMail : t.signUpClosed}
          </p>
        ) : (
          <form onSubmit={submit} className="space-y-4">
            {signUp.error ? (
              <div
                role="alert"
                className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
              >
                {passwordProblem(signUp.error, t) ?? describeError(signUp.error)}
              </div>
            ) : null}
            <div>
              <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
                {t.name}
              </label>
              <input
                id={nameId}
                required
                autoComplete="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor={emailId} className="mb-1.5 block text-sm font-medium">
                {t.email}
              </label>
              <input
                id={emailId}
                type="email"
                required
                autoComplete="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor={passwordId} className="mb-1.5 block text-sm font-medium">
                {t.password}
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
            <button
              type="submit"
              disabled={signUp.isPending}
              className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {signUp.isPending ? t.creatingAccount : t.signUpSubmit}
            </button>
          </form>
        )}
        <p className="mt-5 text-center text-sm">
          <Link
            to="/sign-in"
            className="text-[var(--db-accent)] underline-offset-2 hover:underline"
          >
            {t.signUpHaveAccount}
          </Link>
        </p>
      </div>
    </main>
  )
}
