import { useNavigate } from '@tanstack/react-router'
import { Database, Fingerprint } from 'lucide-react'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useRegistration } from '../lib/api/admin'
import { describe as describeError } from '../lib/api/errors'
import { useProxySignIn, useSignInOptions } from '../lib/api/identities'
import { pendingInvitation } from '../lib/api/invitations'
import { useSignIn } from '../lib/api/queries'
import { useCompleteSignIn, usePasskeySignIn, usePendingSignIn } from '../lib/api/twoFactor'
import { fill, useI18n } from '../lib/i18n'
import { ssoErrorMessage, useTakenSearchParams } from '../lib/ssoErrors'
import { passkeyCancelled, passkeysSupported } from '../lib/webauthn'

const inputClass =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const primaryClass =
  'w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const secondaryClass =
  'flex w-full items-center justify-center gap-2 rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-4 py-2.5 text-sm font-medium text-[var(--db-text)] transition hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const linkClass =
  'text-sm text-[var(--db-accent)] underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

export function SignInPage() {
  const { t } = useI18n()
  const navigate = useNavigate()
  // Someone who came from an invitation goes back to accept it.
  const home = useCallback(
    () => navigate({ to: pendingInvitation() ? '/invite' : '/' }),
    [navigate],
  )
  const signIn = useSignIn()
  const registration = useRegistration() // M4 admin: offers sign-up while it is open
  const options = useSignInOptions()
  const proxySignIn = useProxySignIn()
  const passkeySignIn = usePasskeySignIn()
  // An error code the server sent back after a sign-in at a provider, or the
  // step to show when a provider sign-in still needs the second factor.
  const params = useTakenSearchParams(['error', 'step'])
  const ssoError = params.error
  const [step, setStep] = useState<'password' | 'second-factor'>(
    params.step === 'second-factor' ? 'second-factor' : 'password',
  )
  const triedProxy = useRef(false)

  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const emailId = useId()
  const passwordId = useId()
  const errorId = useId()

  useEffect(() => {
    document.title = `${t.signIn} | ${t.appName}`
  }, [t])

  // Behind a trusted sign-in proxy the person is already signed in there.
  useEffect(() => {
    if (!options.data?.proxy || triedProxy.current || ssoError || step !== 'password') return
    triedProxy.current = true
    proxySignIn.mutate(undefined, {
      onSuccess: (result) => {
        if (result.session) void home()
        else setStep('second-factor')
      },
    })
  }, [options.data?.proxy, proxySignIn, home, ssoError, step])

  const providers = options.data?.providers ?? []
  const passkeyError =
    passkeySignIn.error && !passkeyCancelled(passkeySignIn.error) ? passkeySignIn.error : null
  const error = signIn.error ?? proxySignIn.error ?? passkeyError

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const result = await signIn.mutateAsync({ email: email.trim(), password })
      setPassword('')
      if (result.session) await home()
      else setStep('second-factor')
    } catch {
      // Displayed via mutation error.
    }
  }

  const startOver = () => {
    signIn.reset()
    proxySignIn.reset()
    setStep('password')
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

        {proxySignIn.isPending ? (
          <p role="status" className="mb-4 text-sm text-[var(--db-text-muted)]">
            {t.signingInThroughProxy}
          </p>
        ) : null}

        {step === 'second-factor' ? (
          <SecondFactorStep onDone={() => void home()} onStartOver={startOver} />
        ) : null}

        {step === 'password' && (error || ssoError) ? (
          <div
            id={errorId}
            role="alert"
            className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
          >
            {error ? describeError(error) : ssoErrorMessage(ssoError ?? '', t)}
          </div>
        ) : null}

        {step === 'password' && providers.length > 0 ? (
          <div className="mb-5 space-y-2">
            {providers.map((provider) => (
              <a
                key={provider.id}
                href={provider.startUrl}
                className="flex w-full items-center justify-center rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-4 py-2.5 text-sm font-medium text-[var(--db-text)] transition hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                {fill(t.signInWith, { provider: provider.name })}
              </a>
            ))}
            <p className="pt-2 text-center text-xs text-[var(--db-text-muted)]">{t.signInOr}</p>
          </div>
        ) : null}

        {step === 'password' ? (
          <form onSubmit={handleSubmit} className="space-y-4">
            <div>
              <label htmlFor={emailId} className="mb-1.5 block text-sm font-medium">
                {t.email}
              </label>
              <input
                id={emailId}
                type="email"
                required
                autoComplete="email"
                aria-invalid={error ? true : undefined}
                aria-describedby={error ? errorId : undefined}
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
                autoComplete="current-password"
                aria-invalid={error ? true : undefined}
                aria-describedby={error ? errorId : undefined}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className={inputClass}
              />
            </div>

            <button
              type="submit"
              disabled={signIn.isPending}
              className="w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {signIn.isPending ? t.signingIn : t.signIn}
            </button>
            {passkeysSupported() ? (
              <button
                type="button"
                disabled={passkeySignIn.isPending}
                onClick={() => passkeySignIn.mutate(undefined, { onSuccess: () => void home() })}
                className={secondaryClass}
              >
                <Fingerprint aria-hidden="true" className="h-4 w-4" />
                {t.signInWithPasskey}
              </button>
            ) : null}
          </form>
        ) : null}
        {step === 'password' && registration.data?.passwordSignUp ? (
          <p className="mt-5 text-center text-sm">
            <a
              href="/sign-up"
              className={linkClass}
              onClick={(e) => {
                e.preventDefault()
                void navigate({ to: '/sign-up' })
              }}
            >
              {t.signUpLink}
            </a>
          </p>
        ) : null}
      </div>
    </main>
  )
}

/**
 * The second step of signing in: a code from the authenticator app, a
 * recovery code or a passkey, whichever the account has.
 */
function SecondFactorStep({
  onDone,
  onStartOver,
}: {
  onDone: () => void
  onStartOver: () => void
}) {
  const { t } = useI18n()
  const pending = usePendingSignIn(true)
  const complete = useCompleteSignIn()
  const methods = pending.data?.methods ?? []
  const hasCode = methods.includes('totp')
  const hasRecovery = methods.includes('recovery_code')
  const hasPasskey = methods.includes('passkey') && passkeysSupported()
  const [recovery, setRecovery] = useState(false)
  const [code, setCode] = useState('')
  const fieldId = useId()
  const useRecovery = recovery || (!hasCode && hasRecovery)

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const value = code.trim()
    if (!value) return
    complete.mutate(useRecovery ? { recoveryCode: value } : { code: value }, {
      onSuccess: onDone,
      onError: () => setCode(''),
    })
  }

  const problem =
    pending.error ?? (complete.error && !passkeyCancelled(complete.error) ? complete.error : null)

  return (
    <section aria-labelledby={`${fieldId}-title`} className="space-y-4">
      <div>
        <h2 id={`${fieldId}-title`} className="text-base font-semibold">
          {t.secondFactorTitle}
        </h2>
        <p className="mt-1 text-sm text-[var(--db-text-muted)]">{t.secondFactorHint}</p>
      </div>
      {problem ? (
        <div
          id={`${fieldId}-error`}
          role="alert"
          className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
        >
          {describeError(problem)}
        </div>
      ) : null}
      {pending.data && (hasCode || hasRecovery) ? (
        <form onSubmit={submit} className="space-y-3">
          <div>
            <label htmlFor={fieldId} className="mb-1.5 block text-sm font-medium">
              {useRecovery ? t.secondFactorRecoveryCode : t.secondFactorCode}
            </label>
            <input
              id={fieldId}
              // biome-ignore lint/a11y/noAutofocus: the only field of this step
              autoFocus
              type="text"
              inputMode={useRecovery ? 'text' : 'numeric'}
              autoComplete="one-time-code"
              aria-invalid={problem ? true : undefined}
              aria-describedby={problem ? `${fieldId}-error` : undefined}
              spellCheck={false}
              value={code}
              onChange={(e) => setCode(e.target.value)}
              className={inputClass}
            />
            {useRecovery ? (
              <p className="mt-1 text-xs text-[var(--db-text-muted)]">
                {t.secondFactorRecoveryHint}
              </p>
            ) : null}
          </div>
          <button
            type="submit"
            disabled={complete.isPending || !code.trim()}
            className={primaryClass}
          >
            {complete.isPending ? t.secondFactorVerifying : t.secondFactorVerify}
          </button>
        </form>
      ) : null}
      {hasPasskey ? (
        <button
          type="button"
          disabled={complete.isPending}
          onClick={() => complete.mutate({ passkey: true }, { onSuccess: onDone })}
          className={secondaryClass}
        >
          <Fingerprint aria-hidden="true" className="h-4 w-4" />
          {t.secondFactorUsePasskey}
        </button>
      ) : null}
      <div className="flex flex-wrap justify-between gap-2">
        {hasCode && hasRecovery ? (
          <button
            type="button"
            onClick={() => {
              setRecovery(!recovery)
              setCode('')
              complete.reset()
            }}
            className={linkClass}
          >
            {recovery ? t.secondFactorUseCode : t.secondFactorUseRecovery}
          </button>
        ) : (
          <span />
        )}
        <button type="button" onClick={onStartOver} className={linkClass}>
          {t.secondFactorStartOver}
        </button>
      </div>
    </section>
  )
}
