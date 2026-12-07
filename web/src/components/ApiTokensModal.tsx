import { Bot, Copy, ExternalLink, KeyRound, Trash2 } from 'lucide-react'
import { type FormEvent, useMemo, useRef, useState } from 'react'
import { describe as describeError, needsReauthentication } from '../lib/api/errors'
import type { TokenGrant } from '../lib/api/generated'
import {
  type ApiToken,
  useApiTokens,
  useBases,
  useCreateApiToken,
  useRevokeApiToken,
  useSession,
} from '../lib/api/queries'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { useCopy } from '../lib/useCopy'
import { Modal } from './Modal'
import { ReauthPrompt } from './ReauthPrompt'
import { useToast } from './Toast'

type Capability = TokenGrant['capabilities'] extends Array<infer C> | null ? C : never
/** The capabilities a person chooses; read is always on. */
type Optional = Exclude<Capability, 'read'>
type Mode = 'none' | 'all' | 'some'

/** What is chosen for one workspace. */
interface Choice {
  mode: Mode
  bases: string[]
  caps: Optional[]
}

const EMPTY: Choice = { mode: 'none', bases: [], caps: [] }

const EXPIRY_DAYS = [7, 30, 90, 365] as const

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

function expiryLabel(days: number, t: Messages) {
  return days === 365 ? t.apiTokenYear : fill(t.apiTokenDays, { n: days })
}

function capabilityWord(c: Capability, t: Messages) {
  switch (c) {
    case 'read':
      return t.apiTokenShortRead
    case 'records':
      return t.apiTokenShortRecords
    case 'schema':
      return t.apiTokenShortSchema
    case 'delete':
      return t.apiTokenShortDelete
    case 'manage':
      return t.apiTokenShortManage
    case 'personal':
      return t.apiTokenShortPersonal
  }
}

function viaWord(via: string | undefined, t: Messages) {
  switch (via) {
    case 'api':
      return t.apiTokenViaApi
    case 'mcp':
      return t.apiTokenViaMcp
    case 'cli':
      return t.apiTokenViaCli
    default:
      return ''
  }
}

/** A grant in words: "Home: Read + Records · CRM, Inventory". */
function GrantSummary({ grant, workspace }: { grant: TokenGrant; workspace: string }) {
  const { t } = useI18n()
  const limited = grant.baseIds != null
  const bases = useBases(limited ? grant.workspaceId : undefined)
  const names = new Map((bases.data ?? []).map((b) => [b.id, b.name]))
  const where = limited
    ? (grant.baseIds ?? []).map((id) => names.get(id) ?? t.apiTokenUnknownBase).join(', ')
    : t.apiTokenScopeAll
  const what = (grant.capabilities ?? []).map((c) => capabilityWord(c, t)).join(' + ')
  return (
    <>
      {workspace}: {what} · {where}
    </>
  )
}

/** One workspace of the form: all bases or chosen ones, and the capabilities. */
function GrantEditor({
  workspace,
  choice,
  onChange,
}: {
  workspace: { id: string; name: string; role: string }
  choice: Choice
  onChange: (next: Choice) => void
}) {
  const { t } = useI18n()
  const bases = useBases(choice.mode === 'some' ? workspace.id : undefined)
  const limited = choice.mode === 'some'
  // Until personal data has its own permission, owners and admins have it.
  const mayHavePersonal = workspace.role === 'owner' || workspace.role === 'admin'
  const toggle = (cap: Optional) =>
    onChange({
      ...choice,
      caps: choice.caps.includes(cap)
        ? choice.caps.filter((c) => c !== cap)
        : [...choice.caps, cap],
    })
  const capBox = (cap: Optional, label: string, disabled = false) => (
    <label className="flex items-center gap-2 text-sm">
      <input
        type="checkbox"
        checked={choice.caps.includes(cap) && !disabled}
        disabled={disabled}
        onChange={() => toggle(cap)}
      />
      {label}
    </label>
  )

  return (
    <li className="space-y-2 py-2">
      <div className="flex items-center justify-between gap-3">
        <span className="truncate text-sm font-medium">{workspace.name}</span>
        <select
          aria-label={fill(t.apiTokenAccessFor, { name: workspace.name })}
          value={choice.mode}
          onChange={(e) => {
            const mode = e.target.value as Mode
            onChange({
              ...choice,
              mode,
              // manage is never offered together with chosen bases.
              caps: mode === 'some' ? choice.caps.filter((c) => c !== 'manage') : choice.caps,
            })
          }}
          className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs"
        >
          <option value="none">{t.apiTokenAccessNone}</option>
          <option value="all">{t.apiTokenScopeAll}</option>
          <option value="some">{t.apiTokenScopeSome}</option>
        </select>
      </div>
      {limited ? (
        <fieldset className="ml-3">
          <legend className="sr-only">{fill(t.apiTokenBasesFor, { name: workspace.name })}</legend>
          {bases.data && bases.data.length === 0 ? (
            <p className="text-xs text-[var(--db-text-muted)]">{t.apiTokenNoBases}</p>
          ) : null}
          <ul className="grid gap-1 sm:grid-cols-2">
            {(bases.data ?? []).map((b) => (
              <li key={b.id}>
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={choice.bases.includes(b.id)}
                    onChange={() =>
                      onChange({
                        ...choice,
                        bases: choice.bases.includes(b.id)
                          ? choice.bases.filter((id) => id !== b.id)
                          : [...choice.bases, b.id],
                      })
                    }
                  />
                  {b.name}
                </label>
              </li>
            ))}
          </ul>
        </fieldset>
      ) : null}
      {choice.mode !== 'none' ? (
        <fieldset className="ml-3 space-y-1">
          <legend className="sr-only">
            {fill(t.apiTokenCapabilitiesFor, { name: workspace.name })}
          </legend>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked disabled readOnly />
            {t.apiTokenCapRead}
          </label>
          {capBox('records', t.apiTokenCapRecords)}
          {capBox('schema', t.apiTokenCapSchema)}
          {capBox('delete', t.apiTokenCapDelete)}
          {mayHavePersonal ? (
            <details>
              <summary className="cursor-pointer text-xs text-[var(--db-text-muted)]">
                {t.apiTokenMore}
              </summary>
              <div className="mt-1 space-y-0.5">
                {capBox('personal', t.apiTokenCapPersonal)}
                <p className="text-xs text-[var(--db-text-muted)]">{t.apiTokenPersonalHint}</p>
              </div>
            </details>
          ) : null}
          <details>
            <summary className="cursor-pointer text-xs text-[var(--db-text-muted)]">
              {t.apiTokenAdvanced}
            </summary>
            <div className="mt-1 space-y-0.5">
              {capBox('manage', t.apiTokenCapManage, limited)}
              <p role="note" className="text-xs text-[var(--db-danger)]">
                {t.apiTokenManageWarning}
              </p>
            </div>
          </details>
        </fieldset>
      ) : null}
    </li>
  )
}

/**
 * The signed-in user's personal access tokens: create one with a name, an
 * expiry and an access level per workspace, copy its secret the one time it
 * is shown, and revoke it. The server stores only a hash of the secret, and a
 * token never does more than the user's current role allows.
 */
export function ApiTokensModal({
  open,
  onClose,
  onConnectAgent,
}: {
  open: boolean
  onClose: () => void
  /** Opens the "Connect an AI agent" dialog (M6-A09). */
  onConnectAgent?: () => void
}) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const tokens = useApiTokens(open)
  const create = useCreateApiToken()
  const revoke = useRevokeApiToken()

  const workspaces = session?.workspaces ?? []
  const [name, setName] = useState('')
  const [days, setDays] = useState<number>(90)
  const [choices, setChoices] = useState<Record<string, Choice>>({})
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
    const grants: TokenGrant[] = []
    for (const w of workspaces) {
      const choice = choices[w.id] ?? EMPTY
      if (choice.mode === 'none') continue
      if (choice.mode === 'some' && choice.bases.length === 0) {
        setFormError(fill(t.apiTokenNeedsBase, { name: w.name }))
        return
      }
      grants.push({
        workspaceId: w.id,
        ...(choice.mode === 'some' ? { baseIds: choice.bases } : {}),
        capabilities: ['read', ...choice.caps],
      })
    }
    if (grants.length === 0) {
      setFormError(t.apiTokenNeedsScope)
      return
    }
    setFormError(null)
    setConfirming(false)
    create.mutate(
      { name: name.trim(), expiresInDays: days, grants },
      {
        onSuccess: (created) => {
          setSecret(created.secret)
          setName('')
          setChoices({})
        },
        onError: (problem) => setConfirming(needsReauthentication(problem)),
      },
    )
  }

  // Without a clipboard the secret stays selectable in the field.
  const copySecret = useCopy()
  const copy = async () => {
    if (secret) await copySecret(secret, t.apiTokenCopied)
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
      {onConnectAgent ? (
        <button
          type="button"
          onClick={onConnectAgent}
          className="mb-4 ml-4 inline-flex items-center gap-1 text-sm font-medium text-[var(--db-accent)] hover:underline"
        >
          <Bot aria-hidden="true" className="h-3.5 w-3.5" />
          {t.connectAgentEntry}
        </button>
      ) : null}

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
                <GrantEditor
                  key={w.id}
                  workspace={w}
                  choice={choices[w.id] ?? EMPTY}
                  onChange={(next) => setChoices({ ...choices, [w.id]: next })}
                />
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
                  <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-normal text-[var(--db-text-muted)]">
                    {token.kind === 'oauth' ? t.apiTokenKindApp : t.apiTokenKindPersonal}
                  </span>
                  {ended ? (
                    <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-normal text-[var(--db-text-muted)]">
                      {ended}
                    </span>
                  ) : null}
                </p>
                <p className="truncate text-xs text-[var(--db-text-muted)]">
                  {(token.grants ?? []).map((g, i) => (
                    <span key={g.workspaceId}>
                      {i > 0 ? ' · ' : null}
                      <GrantSummary grant={g} workspace={workspaceName(g.workspaceId)} />
                    </span>
                  ))}
                </p>
                <p className="text-xs text-[var(--db-text-muted)]">
                  {fill(t.apiTokenExpires, { date: date.format(new Date(token.expiresAt)) })}
                  {' · '}
                  {token.lastUsedAt
                    ? fill(t.apiTokenLastUsed, { date: date.format(new Date(token.lastUsedAt)) }) +
                      (token.lastUsedVia
                        ? ` ${fill(t.apiTokenVia, { via: viaWord(token.lastUsedVia, t) })}`
                        : '')
                    : t.apiTokenNeverUsed}
                  {token.calls24h > 0
                    ? ` · ${
                        token.lastTool
                          ? fill(t.apiTokenCalls, {
                              count: String(token.calls24h),
                              tool: token.lastTool,
                            })
                          : fill(t.apiTokenCallsNoTool, { count: String(token.calls24h) })
                      }`
                    : ''}
                </p>
              </div>
              {token.revokedAt ? null : token.kind === 'oauth' ? (
                <p className="max-w-40 shrink-0 text-right text-[11px] text-[var(--db-text-muted)]">
                  {t.connectedAppsManagedHere}
                </p>
              ) : (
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
