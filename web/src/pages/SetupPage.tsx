import { useNavigate } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { EnrolSecondFactor } from '../components/EnrolSecondFactor'
import { RecoveryKit } from '../components/RecoveryKit'
import { useToast } from '../components/Toast'
import { describe as describeError } from '../lib/api/errors'
import { useCompleteSetup } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { passwordProblem } from '../lib/passwordProblem'
import { setSetupKitPending } from '../lib/setupKit'

export function SetupPage() {
  const { t } = useI18n()
  const navigate = useNavigate()
  const { clear: clearToasts } = useToast()
  const completeSetup = useCompleteSetup()

  const [token, setToken] = useState('')
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [workspaceName, setWorkspaceName] = useState('')
  // After the account exists, setup goes on with a second factor and
  // ends with the recovery kit.
  const [step, setStep] = useState<'account' | 'factor' | 'kit'>('account')
  const kitStep = step === 'kit'

  const stepNumber = step === 'account' ? 1 : step === 'factor' ? 2 : 3
  const passwordRuleId = useId()
  const tokenId = useId()
  const tokenHintId = useId()
  const nameId = useId()
  const emailId = useId()
  const passwordId = useId()
  const workspaceId = useId()

  useEffect(() => {
    document.title = `${t.setupTitle} | ${t.appName}`
  }, [t])

  // A toast from one step (such as "authenticator app is on") must not follow the person to the next.
  // biome-ignore lint/correctness/useExhaustiveDependencies: runs on step change only
  useEffect(() => {
    clearToasts()
  }, [step])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    // Keep the router on this page: the account and its session exist before
    // the kit is confirmed.
    setSetupKitPending(true)
    try {
      await completeSetup.mutateAsync({
        token: token.trim(),
        name: name.trim(),
        email: email.trim(),
        password,
        workspaceName: workspaceName.trim() || undefined,
      })
      setStep('factor')
    } catch {
      setSetupKitPending(false)
      // Error is displayed from mutation state.
    }
  }

  // Setup completes only when the admin has confirmed the kit.
  const finish = async () => {
    setSetupKitPending(false)
    await navigate({ to: '/' })
  }

  return (
    <main className="flex min-h-full items-start justify-center bg-[var(--db-bg)] p-6 pt-[10vh]">
      <div
        className={`w-full ${step === 'account' ? 'max-w-md' : 'max-w-xl'} rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm`}
      >
        <div className="mb-2 flex justify-end gap-1.5" aria-hidden="true">
          {[1, 2, 3].map((n) => (
            <span
              key={n}
              data-testid="setup-dot"
              data-active={n <= stepNumber}
              className={`h-1.5 w-6 rounded-full ${n <= stepNumber ? 'bg-[var(--db-accent)]' : 'bg-[var(--db-border)]'}`}
            />
          ))}
        </div>
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-xl font-semibold tracking-tight">
              {kitStep ? t.setupKitTitle : step === 'factor' ? t.setupFactorTitle : t.setupTitle}
            </h1>
            <p className="text-xs font-medium text-[var(--db-text-muted)]">
              {fill(t.setupStepOf, { n: stepNumber })}
            </p>
            <p className="text-sm text-[var(--db-text-muted)]">
              {kitStep
                ? t.setupKitSubtitle
                : step === 'factor'
                  ? t.setupFactorSubtitle
                  : t.setupSubtitle}
            </p>
          </div>
        </div>

        {step === 'factor' ? (
          <>
            <p className="mb-4 text-sm">{t.setupFactorIntro}</p>
            <EnrolSecondFactor
              onDone={() => setStep('kit')}
              continueLabel={t.setupFactorContinue}
              waitingHint={t.setupFactorWaiting}
            />
          </>
        ) : null}
        {kitStep ? <RecoveryKit onConfirmed={finish} /> : null}

        <form hidden={step !== 'account'} onSubmit={handleSubmit} className="space-y-4">
          {completeSetup.error ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
            >
              {passwordProblem(completeSetup.error, t) ?? describeError(completeSetup.error)}
            </div>
          ) : null}

          <div>
            <label htmlFor={tokenId} className="mb-1.5 block text-sm font-medium">
              {t.setupToken}
            </label>
            <input
              id={tokenId}
              type="text"
              required
              autoComplete="off"
              spellCheck={false}
              aria-describedby={tokenHintId}
              value={token}
              onChange={(e) => setToken(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 font-mono text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
            <p id={tokenHintId} className="mt-1 text-xs text-[var(--db-text-muted)]">
              {t.setupTokenHint}
            </p>
          </div>

          <div>
            <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
              {t.name}
            </label>
            <input
              id={nameId}
              type="text"
              required
              autoComplete="name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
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
              minLength={12}
              aria-describedby={passwordRuleId}
              autoComplete="new-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
            <p id={passwordRuleId} className="mt-1 text-xs text-[var(--db-text-muted)]">
              {fill(t.setupPasswordRule, { n: 12 })}
            </p>
          </div>

          <div>
            <label htmlFor={workspaceId} className="mb-1.5 block text-sm font-medium">
              {t.workspaceName}
            </label>
            <input
              id={workspaceId}
              type="text"
              value={workspaceName}
              onChange={(e) => setWorkspaceName(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <button
            type="submit"
            disabled={completeSetup.isPending}
            className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {completeSetup.isPending ? t.creatingAccount : t.setupSubmit}
          </button>
        </form>
      </div>
    </main>
  )
}
