import { useNavigate } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useSignIn } from '../lib/api/queries'
import { useI18n } from '../lib/i18n'

export function SignInPage() {
  const { t } = useI18n()
  const navigate = useNavigate()
  const signIn = useSignIn()

  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const emailId = useId()
  const passwordId = useId()

  useEffect(() => {
    document.title = `${t.signIn} | ${t.appName}`
  }, [t])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await signIn.mutateAsync({ email: email.trim(), password })
      await navigate({ to: '/' })
    } catch {
      // Displayed via mutation error.
    }
  }

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-sm rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-xl font-semibold tracking-tight">{t.signInTitle}</h1>
            <p className="text-sm text-[var(--db-text-muted)]">{t.signInSubtitle}</p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-4">
          {signIn.error ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
            >
              {describeError(signIn.error)}
            </div>
          ) : null}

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
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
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
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <button
            type="submit"
            disabled={signIn.isPending}
            className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {signIn.isPending ? t.signingIn : t.signIn}
          </button>
        </form>
      </div>
    </main>
  )
}
