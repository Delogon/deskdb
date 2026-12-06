import { Bot } from 'lucide-react'
import { useId, useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  settingValue,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, primaryButtonClass } from '../shared'

// M6-A03: the MCP endpoint. A09 adds to this section in wave 2.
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

/** AI and agents: whether AI assistants may connect, and where. */
export function AgentsSection() {
  const { t } = useI18n()
  const settings = useAdminSettings()
  if (settings.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (settings.error) return <ErrorNote error={settings.error} />
  return <AgentsForm items={settings.data ?? []} />
}

export const section: AdminSection = {
  id: 'agents',
  label: 'adminSectionAgents',
  icon: Bot,
  order: 46, // after the sign-in security it belongs with
  Component: AgentsSection,
}
