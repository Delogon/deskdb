import { Trash2 } from 'lucide-react'
import { useMemo } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { TokenGrant } from '../lib/api/generated'
import { useEndOAuthConnection, useOAuthConnections } from '../lib/api/oauth'
import { useBases, useSession } from '../lib/api/queries'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { IdentifiedBy } from './IdentifiedBy'
import { useToast } from './Toast'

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

/** One grant in words: "Home: Read + Records · CRM, Inventory". */
function GrantLine({ grant, workspace }: { grant: TokenGrant; workspace: string }) {
  const { t } = useI18n()
  const limited = grant.baseIds != null
  const bases = useBases(limited ? grant.workspaceId : undefined)
  const names = new Map((bases.data ?? []).map((b) => [b.id, b.name]))
  const where = limited
    ? (grant.baseIds ?? []).map((id) => names.get(id) ?? t.apiTokenUnknownBase).join(', ')
    : t.apiTokenScopeAll
  const what = (grant.capabilities ?? []).map((c) => capabilityWord(c, t)).join(' + ')
  return (
    <p className="break-words text-xs text-[var(--db-text-muted)]">
      {workspace}: {what} · {where}
    </p>
  )
}

/**
 * The apps the person connected through OAuth: who, which bases and what they
 * may do, since when, last use, and Disconnect. Taking access away is as
 * easy here as giving it was on the consent screen.
 */
export function ConnectedApps({ open = true }: { open?: boolean }) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const connections = useOAuthConnections(open)
  const end = useEndOAuthConnection()
  const date = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }), [locale])
  const workspaceName = (id: string) =>
    session?.workspaces?.find((w) => w.id === id)?.name ?? t.apiTokenUnknownWorkspace
  const error = connections.error ?? end.error

  return (
    <section aria-labelledby="connected-apps-title" className="mt-6">
      <h3 id="connected-apps-title" className="text-sm font-semibold">
        {t.connectedAppsTitle}
      </h3>
      <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.connectedAppsHint}</p>
      {error ? (
        <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {connections.data && connections.data.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.connectedAppsNone}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(connections.data ?? []).map((c) => (
          <li key={c.id} className="flex items-start justify-between gap-3 py-2.5">
            <div className="min-w-0">
              <p className="break-words text-sm font-medium">{c.client.name}</p>
              <IdentifiedBy client={c.client} />
              <p className="break-all font-mono text-xs text-[var(--db-text-muted)]">
                {c.client.redirectHost}
              </p>
              {(c.grants ?? []).map((g) => (
                <GrantLine key={g.workspaceId} grant={g} workspace={workspaceName(g.workspaceId)} />
              ))}
              <p className="text-xs text-[var(--db-text-muted)]">
                {fill(t.connectedAppsSince, { date: date.format(new Date(c.createdAt)) })}
                {' · '}
                {c.lastUsedAt
                  ? fill(t.apiTokenLastUsed, { date: date.format(new Date(c.lastUsedAt)) })
                  : t.apiTokenNeverUsed}
                {' · '}
                {fill(t.apiTokenExpires, { date: date.format(new Date(c.expiresAt)) })}
              </p>
            </div>
            <button
              type="button"
              disabled={end.isPending}
              onClick={() =>
                end.mutate(c.id, { onSuccess: () => notify(t.connectedAppsDisconnected, 'info') })
              }
              aria-label={fill(t.connectedAppsDisconnectNamed, { name: c.client.name })}
              className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)] disabled:opacity-60"
            >
              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
              {t.connectedAppsDisconnect}
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}
