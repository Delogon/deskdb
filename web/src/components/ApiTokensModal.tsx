import { Copy, ExternalLink, KeyRound, Trash2 } from 'lucide-react'
import { type FormEvent, useMemo, useRef, useState } from 'react'
import { describe as describeError, needsReauthentication } from '../lib/api/errors'
import {
  type ApiToken,
  useApiTokens,
  useCreateApiToken,
  useRevokeApiToken,
  useSession,
} from '../lib/api/queries'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { ReauthPrompt } from './ReauthPrompt'
import { useToast } from './Toast'

type Access = 'none' | 'read' | 'write'

const EXPIRY_DAYS = [7, 30, 90, 365] as const

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

function expiryLabel(days: number, t: Messages) {
  return days === 365 ? t.apiTokenYear : fill(t.apiTokenDays, { n: days })
}

function accessLabel(access: Access, t: Messages) {
  switch (access) {
    case 'none':
      return t.apiTokenAccessNone
    case 'read':
      return t.apiTokenAccessRead
    case 'write':
      return t.apiTokenAccessWrite
  }
}

/**
 * The signed-in user's personal access tokens: create one with a name, an
 * expiry and an access level per workspace, copy its secret the one time it
 * is shown, and revoke it. The server stores only a hash of the secret, and a
 * token never does more than the user's current role allows.
 */
export function ApiTokensModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const tokens = useApiTokens(open)
  const create = useCreateApiToken()
  const revoke = useRevokeApiToken()

  const workspaces = session?.workspaces ?? []
  const [name, setName] = useState('')
  const [days, setDays] = useState<number>(90)
  const [access, setAccess] = useState<Record<string, Access>>({})
  const [secret, setSecret] = useState<string | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  // Creating a token needs a recent sign-in; the form asks for one when the server does.
  const [confirming, setConfirming] = useState(false)
  const formRef = useRef<HTMLFormElement>(null)

  const date = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }), [locale])
  const workspaceName = (id: string) =>
    workspaces.find((w) => w.id === id)?.name ?? t.apiTokenUnknownWorkspace

  const close = () => {
    setSecret(null)
    setFormError(null)
    onClose()
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const scopes = Object.entries(access)
      .filter((entry): entry is [string, 'read' | 'write'] => entry[1] !== 'none')
      .map(([workspaceId, level]) => ({ workspaceId, access: level }))
    if (scopes.length === 0) {
      setFormError(t.apiTokenNeedsScope)
      return
    }
    setFormError(null)
    setConfirming(false)
    create.mutate(
      { name: name.trim(), expiresInDays: days, scopes },
      {
        onSuccess: (created) => {
          setSecret(created.secret)
          setName('')
          setAccess({})
        },
        onError: (problem) => setConfirming(needsReauthentication(problem)),
      },
    )
  }

  const copy = async () => {
    if (!secret) return
    try {
      await navigator.clipboard.writeText(secret)
      notify(t.apiTokenCopied)
    } catch {
      // The secret stays selectable in the field.
    }
  }

  const state = (token: ApiToken) => {
    if (token.revokedAt) return t.apiTokenStateRevoked
    if (new Date(token.expiresAt) <= new Date()) return t.apiTokenStateExpired
    return null
  }

  const error =
    formError ??
    (create.error && !needsReauthentication(create.error) ? describeError(create.error) : null)

  return (
    <Modal
      open={open}
      onClose={close}
      title={t.apiTokens}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <p className="mb-2 text-sm text-[var(--db-text-muted)]">{t.apiTokensSubtitle}</p>
      <a
        href="/reference"
        target="_blank"
        rel="noopener"
        className="mb-4 inline-flex items-center gap-1 text-sm font-medium text-[var(--db-accent)] hover:underline"
      >
        {t.apiReference}
        <ExternalLink aria-hidden="true" className="h-3.5 w-3.5" />
      </a>

      {secret ? (
        <section
          aria-live="polite"
          className="mb-5 rounded-lg border border-[var(--db-accent)]/40 bg-[var(--db-accent-soft)] p-3"
        >
          <h3 className="text-sm font-semibold">{t.apiTokenSecretTitle}</h3>
          <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.apiTokenSecretHint}</p>
          <div className="flex gap-2">
            <input
              readOnly
              aria-label={t.apiTokenSecretTitle}
              value={secret}
              onFocus={(e) => e.currentTarget.select()}
              className={`${inputClass} font-mono text-xs`}
            />
            <button type="button" onClick={() => void copy()} className={buttonClass}>
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              {t.apiTokenCopy}
            </button>
          </div>
          <button
            type="button"
            onClick={() => setSecret(null)}
            className="mt-2 text-xs font-medium text-[var(--db-text-muted)] hover:underline"
          >
            {t.apiTokenDone}
          </button>
        </section>
      ) : (
        <form
          ref={formRef}
          onSubmit={submit}
          className="mb-5 space-y-3 rounded-lg border border-[var(--db-border-subtle)] p-3"
        >
          <div className="grid gap-3 sm:grid-cols-[1fr_auto]">
            <label className="block text-sm">
              <span className="mb-1 block font-medium">{t.apiTokenName}</span>
              <input
                required
                maxLength={80}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t.apiTokenNamePlaceholder}
                className={inputClass}
              />
            </label>
            <label className="block text-sm">
              <span className="mb-1 block font-medium">{t.apiTokenExpiry}</span>
              <select
                value={days}
                onChange={(e) => setDays(Number(e.target.value))}
                className={inputClass}
              >
                {EXPIRY_DAYS.map((d) => (
                  <option key={d} value={d}>
                    {expiryLabel(d, t)}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <fieldset>
            <legend className="mb-1 text-sm font-medium">{t.apiTokenAccess}</legend>
            <ul className="divide-y divide-[var(--db-border-subtle)]">
              {workspaces.map((w) => (
                <li key={w.id} className="flex items-center justify-between gap-3 py-1.5">
                  <span className="truncate text-sm">{w.name}</span>
                  <select
                    aria-label={fill(t.apiTokenAccessFor, { name: w.name })}
                    value={access[w.id] ?? 'none'}
                    onChange={(e) => setAccess({ ...access, [w.id]: e.target.value as Access })}
                    className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs"
                  >
                    {(['none', 'read', 'write'] as const).map((level) => (
                      <option key={level} value={level}>
                        {accessLabel(level, t)}
                      </option>
                    ))}
                  </select>
                </li>
              ))}
            </ul>
          </fieldset>
          {error ? (
            <p role="alert" className="text-sm text-[var(--db-danger)]">
              {error}
            </p>
          ) : null}
          <button type="submit" disabled={create.isPending} className={buttonClass}>
            <KeyRound aria-hidden="true" className="h-3.5 w-3.5" />
            {t.apiTokenCreate}
          </button>
        </form>
      )}
      {confirming && !secret ? (
        <div className="mb-5">
          <ReauthPrompt
            onDone={() => {
              setConfirming(false)
              formRef.current?.requestSubmit()
            }}
            onCancel={() => {
              setConfirming(false)
              create.reset()
            }}
          />
        </div>
      ) : null}

      {(revoke.error ?? tokens.error) ? (
        <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
          {describeError(revoke.error ?? tokens.error)}
        </p>
      ) : null}
      {tokens.data && tokens.data.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.apiTokenNone}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(tokens.data ?? []).map((token) => {
          const ended = state(token)
          return (
            <li key={token.id} className="flex items-start justify-between gap-3 py-2.5">
              <div className="min-w-0">
                <p className="truncate text-sm font-medium">
                  {token.name}
                  <span className="ml-1.5 font-mono text-xs font-normal text-[var(--db-text-muted)]">
                    …{token.hint}
                  </span>
                  {ended ? (
                    <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-normal text-[var(--db-text-muted)]">
                      {ended}
                    </span>
                  ) : null}
                </p>
                <p className="truncate text-xs text-[var(--db-text-muted)]">
                  {(token.scopes ?? [])
                    .map((s) => `${workspaceName(s.workspaceId)}: ${accessLabel(s.access, t)}`)
                    .join(' · ')}
                </p>
                <p className="text-xs text-[var(--db-text-muted)]">
                  {fill(t.apiTokenExpires, { date: date.format(new Date(token.expiresAt)) })}
                  {' · '}
                  {token.lastUsedAt
                    ? fill(t.apiTokenLastUsed, { date: date.format(new Date(token.lastUsedAt)) })
                    : t.apiTokenNeverUsed}
                </p>
              </div>
              {token.revokedAt ? null : (
                <button
                  type="button"
                  disabled={revoke.isPending}
                  onClick={() =>
                    revoke.mutate(token.id, { onSuccess: () => notify(t.apiTokenRevoked, 'info') })
                  }
                  aria-label={fill(t.apiTokenRevoke, { name: token.name })}
                  title={fill(t.apiTokenRevoke, { name: token.name })}
                  className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
                >
                  <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              )}
            </li>
          )
        })}
      </ul>
    </Modal>
  )
}
