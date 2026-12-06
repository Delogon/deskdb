import { Bot, Copy, ExternalLink } from 'lucide-react'
import { type FormEvent, useId, useRef, useState } from 'react'
import { useUpdateAdminSettings } from '../lib/api/admin'
import { useAgentStatus, useRefreshAgentStatus } from '../lib/api/agents'
import { describe as describeError, needsReauthentication } from '../lib/api/errors'
import type { TokenGrant } from '../lib/api/generated'
import { useBases, useCreateApiToken, useSession } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { CLIENTS, type ClientId, SNIPPET_WHERE, snippetFor } from './ConnectAgentSnippets'
import { Modal } from './Modal'
import { ReauthPrompt } from './ReauthPrompt'
import { useToast } from './Toast'

type Capability = TokenGrant['capabilities'] extends Array<infer C> | null ? C : never
type BaseMode = 'this' | 'some' | 'all'
type Level = 'read' | 'records'
type More = Extract<Capability, 'schema' | 'delete' | 'personal'>

/** The days a token may last, and the one that is chosen first. */
const EXPIRY_DAYS = [7, 30, 90, 365] as const
export const DEFAULT_EXPIRY_DAYS = 30

/** Where the guides for the clients that connect from the vendor's cloud live. */
const GUIDE_CLAUDE_AI_URL = 'https://github.com/Delogon/deskdb/blob/main/docs/agents/claude-ai.md'
const GUIDE_CHATGPT_URL = 'https://github.com/Delogon/deskdb/blob/main/docs/agents/chatgpt.md'
const guideLinkClass =
  'inline-flex items-center gap-0.5 font-medium text-[var(--db-accent)] hover:underline'

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const legendClass = 'mb-1 text-sm font-medium'

/**
 * "Connect an AI agent": picks the client, the bases, what the agent may do
 * and how long, makes the token and shows the snippet that connects the
 * client. The defaults are the safe ones: this base only, read only, 30 days.
 * Changing tables, deleting and personal data sit behind "More"; managing is
 * never offered.
 */
export function ConnectAgentModal({
  open,
  onClose,
  workspaceId,
  baseId,
}: {
  open: boolean
  onClose: () => void
  /** The workspace the dialog starts in. */
  workspaceId?: string
  /** A base to preselect ("this base"). Needs workspaceId. */
  baseId?: string
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const ids = useId()
  const create = useCreateApiToken()
  const status = useAgentStatus(open)
  const refreshStatus = useRefreshAgentStatus()
  const updateSettings = useUpdateAdminSettings()
  const formRef = useRef<HTMLFormElement>(null)

  const workspaces = session?.workspaces ?? []
  const fixedBase = baseId !== undefined && workspaceId !== undefined
  const [client, setClient] = useState<ClientId>('claude-code')
  const [wsChoice, setWsChoice] = useState<string | undefined>(workspaceId)
  const [mode, setMode] = useState<BaseMode>(fixedBase ? 'this' : 'some')
  const [chosen, setChosen] = useState<string[]>([])
  const [level, setLevel] = useState<Level>('read')
  const [more, setMore] = useState<More[]>([])
  const [days, setDays] = useState<number>(DEFAULT_EXPIRY_DAYS)
  const [created, setCreated] = useState<{
    client: ClientId
    secret: string
  } | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [confirming, setConfirming] = useState(false)

  const workspace = workspaces.find((w) => w.id === (wsChoice ?? workspaceId)) ?? workspaces[0]
  const bases = useBases(workspace?.id)
  // Only someone who may see personal data can hand that on to a token.
  const mayHavePersonal = Boolean(workspace?.personalData)
  const labelOf = (id: ClientId) =>
    id === 'other' ? t.connectAgentOther : (CLIENTS.find((c) => c.id === id)?.label ?? '')
  const clientLabel = labelOf(client)

  const close = () => {
    setCreated(null)
    setFormError(null)
    setConfirming(false)
    create.reset()
    onClose()
  }

  const toggle = <T,>(list: T[], item: T) =>
    list.includes(item) ? list.filter((x) => x !== item) : [...list, item]

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!workspace) return
    const baseIds = mode === 'this' ? [baseId as string] : mode === 'some' ? chosen : undefined
    if (baseIds && baseIds.length === 0) {
      setFormError(fill(t.apiTokenNeedsBase, { name: workspace.name }))
      return
    }
    const capabilities: Capability[] = ['read']
    if (level === 'records') capabilities.push('records')
    for (const m of more) {
      if (m === 'personal' && !mayHavePersonal) continue
      capabilities.push(m)
    }
    const scopeName =
      mode === 'this'
        ? (bases.data?.find((b) => b.id === baseId)?.name ?? workspace.name)
        : mode === 'some' && chosen.length === 1
          ? (bases.data?.find((b) => b.id === chosen[0])?.name ?? workspace.name)
          : workspace.name
    setFormError(null)
    setConfirming(false)
    create.mutate(
      {
        name: `${clientLabel} · ${scopeName}`.slice(0, 80),
        expiresInDays: days,
        grants: [
          {
            workspaceId: workspace.id,
            ...(baseIds ? { baseIds } : {}),
            capabilities,
          },
        ],
      },
      {
        onSuccess: (made) => setCreated({ client, secret: made.secret }),
        onError: (problem) => setConfirming(needsReauthentication(problem)),
      },
    )
  }

  const snippet = created
    ? snippetFor(created.client, window.location.origin, created.secret)
    : null
  const copy = async (text: string, message: string) => {
    try {
      await navigator.clipboard.writeText(text)
      notify(message)
    } catch {
      // The text stays selectable.
    }
  }

  const error =
    formError ??
    (create.error && !needsReauthentication(create.error) ? describeError(create.error) : null)
  const off = status.data !== undefined && !status.data.enabled
  const isAdmin = Boolean(session?.user.isAdmin)

  return (
    <Modal
      open={open}
      onClose={close}
      title={t.connectAgentTitle}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <p className="mb-3 text-sm text-[var(--db-text-muted)]">{t.connectAgentIntro}</p>

      {off ? (
        <div
          role="status"
          className="mb-4 rounded-lg border border-[var(--db-warning)]/50 bg-[var(--db-surface-muted)] p-3 text-sm"
        >
          <p className="font-medium">{t.connectAgentOff}</p>
          {isAdmin && !status.data?.locked ? (
            <>
              <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.connectAgentOffAdmin}</p>
              {updateSettings.error ? (
                <p role="alert" className="mt-1 text-xs text-[var(--db-danger)]">
                  {describeError(updateSettings.error)}
                </p>
              ) : null}
              <button
                type="button"
                disabled={updateSettings.isPending}
                onClick={() =>
                  updateSettings.mutate(
                    { 'mcp.enabled': true },
                    { onSuccess: () => refreshStatus() },
                  )
                }
                className={`${buttonClass} mt-2`}
              >
                {t.connectAgentTurnOn}
              </button>
            </>
          ) : isAdmin ? (
            <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.connectAgentOffLocked}</p>
          ) : (
            <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.connectAgentOffAsk}</p>
          )}
        </div>
      ) : null}

      {created && snippet ? (
        <section aria-live="polite" className="space-y-3">
          <h3 className="text-sm font-semibold">
            {fill(t.connectAgentSnippetTitle, {
              client: labelOf(created.client),
            })}
          </h3>
          <p className="text-xs text-[var(--db-text-muted)]">{t[SNIPPET_WHERE[created.client]]}</p>
          <textarea
            readOnly
            aria-label={t.connectAgentSnippet}
            value={snippet.text}
            rows={Math.min(12, snippet.text.split('\n').length + 1)}
            onFocus={(e) => e.currentTarget.select()}
            className="w-full resize-y rounded-md border border-[var(--db-border)] bg-[var(--db-surface-muted)] p-3 font-mono text-xs"
          />
          <div className="flex flex-wrap items-center gap-3">
            <button
              type="button"
              onClick={() => void copy(snippet.text, t.connectAgentCopied)}
              className={buttonClass}
            >
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              {t.connectAgentCopy}
            </button>
            {created.client === 'vscode' ? (
              <button
                type="button"
                onClick={() => void copy(created.secret, t.apiTokenCopied)}
                className="text-sm font-medium text-[var(--db-accent)] hover:underline"
              >
                {t.apiTokenCopy}
              </button>
            ) : null}
          </div>
          <p className="text-xs text-[var(--db-text-muted)]">{t.connectAgentSecretHint}</p>
          <button
            type="button"
            onClick={close}
            className="text-xs font-medium text-[var(--db-text-muted)] hover:underline"
          >
            {t.apiTokenDone}
          </button>
        </section>
      ) : (
        <form ref={formRef} onSubmit={submit} className="space-y-4">
          <fieldset>
            <legend className={legendClass}>1. {t.connectAgentClient}</legend>
            <div className="grid gap-1 sm:grid-cols-3">
              {CLIENTS.map((c) => (
                <label key={c.id} className="flex items-center gap-2 text-sm">
                  <input
                    type="radio"
                    name={`${ids}-client`}
                    checked={client === c.id}
                    onChange={() => setClient(c.id)}
                  />
                  {labelOf(c.id)}
                </label>
              ))}
            </div>
            <p className="mt-1.5 text-xs text-[var(--db-text-muted)]">
              {t.connectAgentCloud}{' '}
              <a
                href={GUIDE_CLAUDE_AI_URL}
                target="_blank"
                rel="noopener"
                className={guideLinkClass}
              >
                {t.connectAgentGuideClaudeAi}
                <ExternalLink aria-hidden="true" className="h-3 w-3" />
              </a>{' '}
              <a href={GUIDE_CHATGPT_URL} target="_blank" rel="noopener" className={guideLinkClass}>
                {t.connectAgentGuideChatGpt}
                <ExternalLink aria-hidden="true" className="h-3 w-3" />
              </a>
            </p>
          </fieldset>

          <fieldset>
            <legend className={legendClass}>2. {t.connectAgentBases}</legend>
            {!fixedBase && workspaces.length > 1 ? (
              <select
                aria-label={t.connectAgentWorkspace}
                value={workspace?.id ?? ''}
                onChange={(e) => {
                  setWsChoice(e.target.value)
                  setChosen([])
                }}
                className={`${inputClass} mb-2`}
              >
                {workspaces.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                  </option>
                ))}
              </select>
            ) : null}
            <div className="space-y-1">
              {fixedBase ? (
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="radio"
                    name={`${ids}-bases`}
                    checked={mode === 'this'}
                    onChange={() => setMode('this')}
                  />
                  {fill(t.connectAgentThisBase, {
                    name: bases.data?.find((b) => b.id === baseId)?.name ?? '…',
                  })}
                </label>
              ) : null}
              <label className="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name={`${ids}-bases`}
                  checked={mode === 'some'}
                  onChange={() => setMode('some')}
                />
                {t.apiTokenScopeSome}
              </label>
              {mode === 'some' ? (
                <ul className="ml-6 grid gap-1 sm:grid-cols-2">
                  {(bases.data ?? []).map((b) => (
                    <li key={b.id}>
                      <label className="flex items-center gap-2 text-sm">
                        <input
                          type="checkbox"
                          checked={chosen.includes(b.id)}
                          onChange={() => setChosen(toggle(chosen, b.id))}
                        />
                        {b.name}
                      </label>
                    </li>
                  ))}
                  {bases.data && bases.data.length === 0 ? (
                    <li className="text-xs text-[var(--db-text-muted)]">{t.apiTokenNoBases}</li>
                  ) : null}
                </ul>
              ) : null}
              <label className="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name={`${ids}-bases`}
                  checked={mode === 'all'}
                  onChange={() => setMode('all')}
                />
                {t.apiTokenScopeAll}
              </label>
            </div>
          </fieldset>

          <fieldset>
            <legend className={legendClass}>3. {t.connectAgentMay}</legend>
            <div className="space-y-1">
              <label className="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name={`${ids}-level`}
                  checked={level === 'read'}
                  onChange={() => setLevel('read')}
                />
                {t.connectAgentRead}
              </label>
              <label className="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name={`${ids}-level`}
                  checked={level === 'records'}
                  onChange={() => setLevel('records')}
                />
                {t.connectAgentReadWrite}
              </label>
            </div>
            <details className="mt-1.5">
              <summary className="cursor-pointer text-xs text-[var(--db-text-muted)]">
                {t.apiTokenMore}
              </summary>
              <div className="mt-1 space-y-0.5">
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={more.includes('schema')}
                    onChange={() => setMore(toggle(more, 'schema'))}
                  />
                  {t.apiTokenCapSchema}
                </label>
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={more.includes('delete')}
                    onChange={() => setMore(toggle(more, 'delete'))}
                  />
                  {t.apiTokenCapDelete}
                </label>
                {mayHavePersonal ? (
                  <>
                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        checked={more.includes('personal')}
                        onChange={() => setMore(toggle(more, 'personal'))}
                      />
                      {t.apiTokenCapPersonal}
                    </label>
                    <p className="text-xs text-[var(--db-text-muted)]">
                      {t.connectAgentPersonalHint}
                    </p>
                  </>
                ) : null}
              </div>
            </details>
          </fieldset>

          <div>
            <label htmlFor={`${ids}-expiry`} className={`${legendClass} block`}>
              4. {t.apiTokenExpiry}
            </label>
            <select
              id={`${ids}-expiry`}
              value={days}
              onChange={(e) => setDays(Number(e.target.value))}
              className={`${inputClass} sm:w-48`}
            >
              {EXPIRY_DAYS.map((d) => (
                <option key={d} value={d}>
                  {d === 365 ? t.apiTokenYear : fill(t.apiTokenDays, { n: d })}
                </option>
              ))}
            </select>
          </div>

          {error ? (
            <p role="alert" className="text-sm text-[var(--db-danger)]">
              {error}
            </p>
          ) : null}
          {confirming ? (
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
          ) : null}
          <button type="submit" disabled={create.isPending || !workspace} className={buttonClass}>
            <Bot aria-hidden="true" className="h-3.5 w-3.5" />
            {t.connectAgentCreate}
          </button>
        </form>
      )}
    </Modal>
  )
}
