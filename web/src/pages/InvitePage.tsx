import { useNavigate } from '@tanstack/react-router'
import { Database } from 'lucide-react'
import { type ReactNode, useEffect, useId, useState } from 'react'
import { roleLabel } from '../components/MembersModal'
import { describe as describeError, missing } from '../lib/api/errors'
import { useSignInOptions } from '../lib/api/identities'
import {
  forgetInvitation,
  invitationTokenFromLocation,
  useAcceptInvitation,
  useInvitationPreview,
  useInvitationSingleSignOn,
  useRegisterWithInvitation,
  useRequestInvitation,
} from '../lib/api/invitations'
import { useSession } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { passwordProblem } from '../lib/passwordProblem'

const inputClass =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const primaryClass =
  'w-full rounded-lg bg-[var(--db-accent)] px-4 py-2.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const secondaryClass =
  'flex w-full items-center justify-center rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-4 py-2.5 text-sm font-medium text-[var(--db-text)] transition hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * Where an invitation link leads. The token travels after the #, so it never
 * reaches a server log. A signed-in person accepts with one click; anyone else
 * signs in first, opens an account through an email invitation, or asks for
 * one through a link.
 */
export function InvitePage() {
  const { t, locale } = useI18n()
  const navigate = useNavigate()
  const { session } = useSession()
  const [token] = useState(() => invitationTokenFromLocation())
  const preview = useInvitationPreview(token)
  const options = useSignInOptions()
  const accept = useAcceptInvitation()
  const register = useRegisterWithInvitation()
  const request = useRequestInvitation()
  const sso = useInvitationSingleSignOn()

  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [email, setEmail] = useState('')
  const nameId = useId()
  const passwordId = useId()
  const emailId = useId()

  useEffect(() => {
    document.title = `${t.invitationTitle} | ${t.appName}`
  }, [t])

  const done = (workspaceId?: string) => {
    forgetInvitation()
    void navigate({ href: workspaceId ? `/?joined=${encodeURIComponent(workspaceId)}` : '/' })
  }

  const invitation = preview.data
  const error = accept.error ?? register.error ?? request.error ?? sso.error
  const providers = options.data?.providers ?? []

  let body: ReactNode
  if (!token || (preview.error && missing(preview.error))) {
    body = <p className="text-sm">{t.invitationInvalid}</p>
  } else if (preview.error) {
    body = <p className="text-sm">{describeError(preview.error)}</p>
  } else if (!invitation) {
    body = <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  } else if (invitation.expired) {
    body = <p className="text-sm">{t.invitationExpired}</p>
  } else if (session) {
    const otherEmail =
      invitation.kind === 'email' &&
      invitation.email !== undefined &&
      invitation.email !== session.user.email.toLowerCase()
    body = otherEmail ? (
      <p className="text-sm">
        {fill(t.invitationForOtherEmail, {
          email: invitation.email ?? '',
          you: session.user.email,
        })}
      </p>
    ) : (
      <button
        type="button"
        className={primaryClass}
        disabled={accept.isPending}
        onClick={() =>
          accept.mutate(token, {
            onSuccess: (ws) => done(ws.id),
          })
        }
      >
        {fill(t.invitationAccept, { workspace: invitation.workspaceName })}
      </button>
    )
  } else if (request.isSuccess) {
    body = <p className="text-sm">{fill(t.invitationRequested, { email })}</p>
  } else {
    const signIn = (
      <button
        type="button"
        className={secondaryClass}
        onClick={() => void navigate({ to: '/sign-in' })}
      >
        {t.invitationSignIn}
      </button>
    )
    body = (
      <div className="space-y-4">
        {providers.length > 0 ? (
          <div className="space-y-2">
            {providers.map((provider) => (
              <button
                key={provider.id}
                type="button"
                className={secondaryClass}
                disabled={sso.isPending}
                onClick={() => sso.mutate({ provider: provider.id, token })}
              >
                {fill(t.signInWith, { provider: provider.name })}
              </button>
            ))}
          </div>
        ) : null}
        {invitation.kind === 'email' && invitation.accountExists ? (
          signIn
        ) : invitation.kind === 'email' ? (
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              register.mutate(
                { token, name: name.trim(), password },
                { onSuccess: (s) => done(s.workspaces?.[0]?.id) },
              )
            }}
          >
            <p className="text-sm text-[var(--db-text-muted)]">
              {fill(t.invitationCreateAccount, { email: invitation.email ?? '' })}
            </p>
            <div>
              <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
                {t.name}
              </label>
              <input
                id={nameId}
                required
                maxLength={80}
                autoComplete="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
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
            <button type="submit" className={primaryClass} disabled={register.isPending}>
              {t.invitationJoin}
            </button>
          </form>
        ) : (
          <>
            <form
              className="space-y-4"
              onSubmit={(e) => {
                e.preventDefault()
                request.mutate({ token, email: email.trim(), language: locale })
              }}
            >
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
              <button type="submit" className={primaryClass} disabled={request.isPending}>
                {t.invitationRequest}
              </button>
            </form>
            <p className="text-center text-xs text-[var(--db-text-muted)]">
              {t.invitationHaveAccount}
            </p>
            {signIn}
          </>
        )}
      </div>
    )
  }

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-sm rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <Database aria-hidden="true" className="h-5 w-5" />
          </div>
          <div className="min-w-0">
            <h1 className="text-xl font-semibold tracking-tight">{t.invitationTitle}</h1>
            {invitation && !invitation.expired ? (
              <p className="text-sm text-[var(--db-text-muted)]">
                {fill(invitation.invitedBy ? t.invitationFrom : t.invitationTo, {
                  name: invitation.invitedBy ?? '',
                  workspace: invitation.workspaceName,
                  role: roleLabel(invitation.role, t),
                })}
              </p>
            ) : null}
          </div>
        </div>
        {error ? (
          <div
            role="alert"
            className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3.5 py-2.5 text-sm text-[var(--db-danger)]"
          >
            {passwordProblem(error, t) ?? describeError(error)}
          </div>
        ) : null}
        {body}
      </div>
    </main>
  )
}
