import { Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { IdentifiedBy } from '../../../components/IdentifiedBy'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  settingValue,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { describe as describeError } from '../../../lib/api/errors'
import {
  type AdminClient,
  useAdminOAuthClients,
  useRemoveAdminOAuthClient,
} from '../../../lib/api/oauth'
import { fill, useI18n } from '../../../lib/i18n'
import { buttonClass, ErrorNote } from '../shared'

const OAUTH_ENABLED = 'oauth.enabled'
const MCP_ENABLED = 'mcp.enabled'

function ClientRow({ client }: { client: AdminClient }) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const remove = useRemoveAdminOAuthClient()
  const [confirming, setConfirming] = useState(false)
  const date = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }), [locale])
  return (
    <li className="py-2.5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="break-words text-sm font-medium">
            {client.name}
            {client.blocked ? (
              <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-normal text-[var(--db-text-muted)]">
                {t.adminOAuthBlocked}
              </span>
            ) : null}
          </p>
          <IdentifiedBy client={client} />
          <p className="break-all font-mono text-xs text-[var(--db-text-muted)]">
            {client.redirectHost}
          </p>
          <p className="text-xs text-[var(--db-text-muted)]">
            {fill(t.adminOAuthConnections, { count: client.connections })}
            {client.lastUsedAt
              ? ` · ${fill(t.adminOAuthSeen, { date: date.format(new Date(client.lastUsedAt)) })}`
              : ''}
          </p>
        </div>
        {client.blocked || confirming ? null : (
          <button
            type="button"
            onClick={() => setConfirming(true)}
            aria-label={fill(t.adminOAuthRemoveNamed, { name: client.name })}
            className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
          >
            <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
            {t.adminOAuthRemove}
          </button>
        )}
      </div>
      {confirming ? (
        <div
          role="alertdialog"
          aria-label={fill(t.adminOAuthRemoveNamed, { name: client.name })}
          className="mt-2 space-y-2 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] p-3 text-sm"
        >
          <p>{fill(t.adminOAuthRemoveConfirm, { name: client.name, count: client.connections })}</p>
          <ErrorNote error={remove.error} />
          <div className="flex gap-2">
            <button
              type="button"
              disabled={remove.isPending}
              onClick={() =>
                remove.mutate(client.id, {
                  onSuccess: () => {
                    setConfirming(false)
                    notify(t.adminOAuthRemoved, 'info')
                  },
                })
              }
              className="rounded-lg bg-[var(--db-danger)] px-3 py-1.5 text-sm font-medium text-white disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.adminOAuthRemove}
            </button>
            <button
              type="button"
              onClick={() => {
                setConfirming(false)
                remove.reset()
              }}
              className={buttonClass}
            >
              {t.cancel}
            </button>
          </div>
        </div>
      ) : null}
    </li>
  )
}

function Clients() {
  const { t } = useI18n()
  const clients = useAdminOAuthClients()
  return (
    <section aria-labelledby="oauth-clients-title">
      <h4 id="oauth-clients-title" className="text-sm font-semibold">
        {t.adminOAuthClients}
      </h4>
      <p className="mb-1 text-xs text-[var(--db-text-muted)]">{t.adminOAuthClientsHint}</p>
      {clients.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(clients.error)}
        </p>
      ) : null}
      {clients.data && clients.data.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.adminOAuthNoClients}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(clients.data ?? []).map((c) => (
          <ClientRow key={c.id} client={c} />
        ))}
      </ul>
    </section>
  )
}

function Switch({ items }: { items: readonly InstanceSetting[] }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminSettings()
  const ids = useId()
  const setting = items.find((s) => s.key === OAUTH_ENABLED)
  const mcpOn = settingValue<boolean>(items, MCP_ENABLED) ?? false
  const enabled = settingValue<boolean>(items, OAUTH_ENABLED) ?? false
  if (!setting) {
    return <p className="text-sm text-[var(--db-text-muted)]">{t.adminOAuthUnavailable}</p>
  }
  return (
    <div className="space-y-2">
      <ErrorNote error={update.error} />
      <label className="flex items-start gap-2.5 text-sm font-medium">
        <input
          type="checkbox"
          checked={enabled}
          disabled={setting.locked || update.isPending || (!mcpOn && !enabled)}
          aria-describedby={`${ids}-needs`}
          onChange={(e) =>
            update.mutate(
              { [OAUTH_ENABLED]: e.target.checked },
              { onSuccess: () => notify(t.adminSaved) },
            )
          }
          className="mt-0.5"
        />
        <span>{t.adminOAuthEnable}</span>
      </label>
      <div id={`${ids}-needs`} className="text-xs text-[var(--db-text-muted)]">
        <p>{t.adminOAuthNeeds}</p>
        <ul className="list-disc pl-5">
          <li>{t.adminOAuthNeedsMcp}</li>
          <li>{t.adminOAuthNeedsHttps}</li>
        </ul>
        {setting.locked ? (
          <p className="mt-1">{fill(t.adminLocked, { env: setting.env ?? '' })}</p>
        ) : null}
      </div>
    </div>
  )
}

/**
 * Hosted AI apps (OAuth): the switch, what it needs, and every client that
 * asked to connect with its connections and "Remove and block".
 */
export function OAuthPanel() {
  const { t } = useI18n()
  const settings = useAdminSettings()
  return (
    <section aria-labelledby="oauth-panel-title" className="max-w-xl space-y-4">
      <div>
        <h3 id="oauth-panel-title" className="text-sm font-semibold">
          {t.adminOAuthTitle}
        </h3>
        <p className="text-xs text-[var(--db-text-muted)]">{t.adminOAuthIntro}</p>
      </div>
      {settings.data ? <Switch items={settings.data} /> : null}
      <Clients />
    </section>
  )
}
