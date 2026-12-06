import { Bot, Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  settingValue,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { type AgentToken, useAgentTokens, useRevokeAgentToken } from '../../../lib/api/agents'
import { describe as describeError } from '../../../lib/api/errors'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, primaryButtonClass } from '../shared'
import { OAuthPanel } from './OAuthPanel'

// M6-A03: the MCP endpoint. M6-A09: the tokens used through it.
const MCP_ENABLED = 'mcp.enabled'

/** The address an AI client connects to. */
export function mcpAddress(origin: string): string {
  return `${origin.replace(/\/+$/, '')}/mcp`
}

function AgentsForm({ items }: { items: readonly InstanceSetting[] }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminSettings()
  const ids = useId()
  const setting = items.find((s) => s.key === MCP_ENABLED)
  const [enabled, setEnabled] = useState(settingValue<boolean>(items, MCP_ENABLED) ?? false)

  const submit = (e?: React.FormEvent) => {
    e?.preventDefault()
    update.mutate({ [MCP_ENABLED]: enabled }, { onSuccess: () => notify(t.adminSaved) })
  }

  return (
    <form onSubmit={submit} className="max-w-xl space-y-5">
      <p className="text-sm text-[var(--db-text-muted)]">{t.adminAgentsIntro}</p>
      <ErrorNote error={update.error} onRetry={() => submit()} />

      <div>
        <label className="flex items-start gap-2.5 text-sm font-medium">
          <input
            type="checkbox"
            checked={enabled}
            disabled={setting?.locked}
            onChange={(e) => setEnabled(e.target.checked)}
            className="mt-0.5"
          />
          <span>
            {t.adminAgentsEnable}
            <span className="block text-xs font-normal text-[var(--db-text-muted)]">
              {t.adminAgentsEnableHint}
            </span>
          </span>
        </label>
        {setting?.locked ? (
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">
            {fill(t.adminLocked, { env: setting.env ?? '' })}
          </p>
        ) : null}
      </div>

      <div>
        <label htmlFor={`${ids}-address`} className="mb-1 block text-sm font-medium">
          {t.adminAgentsAddress}
        </label>
        <input
          id={`${ids}-address`}
          readOnly
          value={mcpAddress(window.location.origin)}
          onFocus={(e) => e.currentTarget.select()}
          className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2 font-mono text-sm"
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">
          {enabled ? t.adminAgentsAddressOn : t.adminAgentsAddressOff}
        </p>
      </div>

      <button
        type="submit"
        className={primaryButtonClass}
        disabled={update.isPending || setting?.locked}
      >
        {t.save}
      </button>
    </form>
  )
}

function capabilityWord(c: string, t: Messages): string {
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
    default:
      return c
  }
}

/** One token: who owns it, what it reaches, when it was last used. */
function TokenRow({
  token,
  onRevoke,
  busy,
}: {
  token: AgentToken
  onRevoke: () => void
  busy: boolean
}) {
  const { t, locale } = useI18n()
  const date = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }), [locale])
  return (
    <li className="flex items-start justify-between gap-3 py-2.5">
      <div className="min-w-0">
        <p className="truncate text-sm font-medium">
          {token.name}
          <span className="ml-1.5 font-mono text-xs font-normal text-[var(--db-text-muted)]">
            …{token.hint}
          </span>
        </p>
        <p className="truncate text-xs text-[var(--db-text-muted)]">
          {fill(t.adminAgentTokenOwner, { owner: `${token.ownerName} (${token.ownerEmail})` })}
        </p>
        {(token.grants ?? []).map((g) => (
          <p key={g.workspaceId} className="truncate text-xs text-[var(--db-text-muted)]">
            {g.workspaceName}: {(g.capabilities ?? []).map((c) => capabilityWord(c, t)).join(' + ')}{' '}
            · {g.allBases ? t.adminAgentTokenAllBases : (g.bases ?? []).join(', ')}
          </p>
        ))}
        <p className="text-xs text-[var(--db-text-muted)]">
          {fill(t.adminAgentTokenLastUsed, { date: date.format(new Date(token.lastUsedAt)) })}
        </p>
      </div>
      <button
        type="button"
        disabled={busy}
        onClick={onRevoke}
        aria-label={fill(t.apiTokenRevoke, { name: token.name })}
        title={fill(t.apiTokenRevoke, { name: token.name })}
        className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
      >
        <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </li>
  )
}

/** The tokens that were used through MCP in the last 30 days, with revoke. */
function AgentTokens() {
  const { t } = useI18n()
  const { notify } = useToast()
  const tokens = useAgentTokens()
  const revoke = useRevokeAgentToken()
  const error = tokens.error ?? revoke.error
  return (
    <section aria-labelledby="agent-tokens-title" className="max-w-xl">
      <h3 id="agent-tokens-title" className="text-sm font-semibold">
        {t.adminAgentTokens}
      </h3>
      <p className="mb-1 text-xs text-[var(--db-text-muted)]">{t.adminAgentTokensHint}</p>
      {error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {tokens.data && tokens.data.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.adminAgentTokensNone}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(tokens.data ?? []).map((token) => (
          <TokenRow
            key={token.id}
            token={token}
            busy={revoke.isPending}
            onRevoke={() =>
              revoke.mutate(token.id, { onSuccess: () => notify(t.adminAgentTokenRevoked, 'info') })
            }
          />
        ))}
      </ul>
    </section>
  )
}

/** AI and agents: whether AI assistants may connect, and where. */
export function AgentsSection() {
  const { t } = useI18n()
  const settings = useAdminSettings()
  if (settings.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (settings.error) return <ErrorNote error={settings.error} />
  return (
    <div className="space-y-8">
      <AgentsForm items={settings.data ?? []} />
      <OAuthPanel />
      <AgentTokens />
    </div>
  )
}

export const section: AdminSection = {
  id: 'agents',
  label: 'adminSectionAgents',
  icon: Bot,
  order: 46, // after the sign-in security it belongs with
  Component: AgentsSection,
}
