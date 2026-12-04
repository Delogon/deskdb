import { Fingerprint, ShieldCheck } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useIdentities } from '../lib/api/identities'
import { useReauthenticate, useTwoFactor } from '../lib/api/twoFactor'
import { useI18n } from '../lib/i18n'
import { passkeyCancelled, passkeysSupported } from '../lib/webauthn'

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const quietClass =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * Asks the signed-in person to confirm who they are before a sensitive
 * action: with their password, a code from the authenticator app or a
 * passkey, whichever the account has. The server then allows sensitive
 * actions for a while, and onDone runs the action that was refused.
 */
export function ReauthPrompt({ onDone, onCancel }: { onDone: () => void; onCancel: () => void }) {
  const { t } = useI18n()
  const identities = useIdentities(true)
  const status = useTwoFactor(true)
  const reauth = useReauthenticate()
  const [secret, setSecret] = useState('')
  const fieldId = useId()

  const hasPassword = identities.data?.hasPassword ?? false
  const hasApp = status.data?.totp ?? false
  const hasPasskey = (status.data?.passkeys.length ?? 0) > 0 && passkeysSupported()
  // With a second factor on the account the server refuses a password alone,
  // so ask for a code or a passkey instead.
  const hasSecondFactor = hasApp || (status.data?.passkeys.length ?? 0) > 0
  const usePassword = hasPassword && !hasSecondFactor
  const loading = identities.isPending || status.isPending

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const value = secret.trim()
    if (!value) return
    reauth.mutate(usePassword ? { password: secret } : { code: value }, {
      onSuccess: () => {
        setSecret('')
        onDone()
      },
    })
  }

  const error = reauth.error && !passkeyCancelled(reauth.error) ? reauth.error : null

  return (
    <section
      aria-labelledby={`${fieldId}-title`}
      className="rounded-lg border border-[var(--db-accent)]/40 bg-[var(--db-surface-subtle)] p-3"
    >
      <h4 id={`${fieldId}-title`} className="flex items-center gap-1.5 text-sm font-semibold">
        <ShieldCheck aria-hidden="true" className="h-4 w-4 text-[var(--db-accent)]" />
        {t.reauthTitle}
      </h4>
      <p className="mt-1 mb-2 text-xs text-[var(--db-text-muted)]">{t.reauthHint}</p>
      {error ? (
        <p role="alert" className="mb-2 text-xs text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {loading ? null : usePassword || hasApp ? (
        <form onSubmit={submit} className="flex flex-wrap items-end gap-2">
          <div className="min-w-40 flex-1">
            <label htmlFor={fieldId} className="mb-1 block text-xs font-medium">
              {usePassword ? t.reauthPassword : t.reauthCode}
            </label>
            <input
              id={fieldId}
              type={usePassword ? 'password' : 'text'}
              inputMode={usePassword ? undefined : 'numeric'}
              autoComplete={usePassword ? 'current-password' : 'one-time-code'}
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              className={inputClass}
            />
          </div>
          <button
            type="submit"
            disabled={reauth.isPending || !secret.trim()}
            className={buttonClass}
          >
            {t.reauthConfirm}
          </button>
        </form>
      ) : !hasPasskey ? (
        <p className="text-xs text-[var(--db-text-muted)]">{t.reauthSignInAgain}</p>
      ) : null}
      <div className="mt-2 flex flex-wrap gap-2">
        {hasPasskey ? (
          <button
            type="button"
            disabled={reauth.isPending}
            onClick={() => reauth.mutate({ passkey: true }, { onSuccess: onDone })}
            className={quietClass}
          >
            <Fingerprint aria-hidden="true" className="h-4 w-4" />
            {t.reauthPasskey}
          </button>
        ) : null}
        <button type="button" onClick={onCancel} className={quietClass}>
          {t.cancel}
        </button>
      </div>
    </section>
  )
}
