import { UserPlus } from 'lucide-react'
import { useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  settingValue,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, inputClass, primaryButtonClass } from '../shared'

const MODE = 'registration.mode'
const DOMAINS = 'registration.domains'
type Mode = 'closed' | 'open' | 'domains'

function RegistrationForm({ items }: { items: readonly InstanceSetting[] }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminSettings()
  const modeSetting = items.find((s) => s.key === MODE)
  const domainsSetting = items.find((s) => s.key === DOMAINS)
  const [mode, setMode] = useState<Mode>((settingValue<Mode>(items, MODE) ?? 'closed') as Mode)
  const [domains, setDomains] = useState((settingValue<string[]>(items, DOMAINS) ?? []).join('\n'))

  const modes: { value: Mode; label: string; hint: string }[] = [
    { value: 'closed', label: t.adminRegClosed, hint: t.adminRegClosedHint },
    { value: 'open', label: t.adminRegOpen, hint: t.adminRegOpenHint },
    { value: 'domains', label: t.adminRegDomains, hint: t.adminRegDomainsHint },
  ]

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const values: Record<string, unknown> = {}
    if (!modeSetting?.locked) values[MODE] = mode
    if (!domainsSetting?.locked) {
      values[DOMAINS] = domains
        .split(/[\s,;]+/)
        .map((d) => d.trim())
        .filter(Boolean)
    }
    update.mutate(values, { onSuccess: () => notify(t.adminSaved) })
  }

  return (
    <form onSubmit={submit} className="max-w-xl space-y-5">
      <ErrorNote error={update.error} />
      <fieldset className="space-y-2" disabled={modeSetting?.locked}>
        <legend className="mb-1 text-sm font-medium">{t.adminRegMode}</legend>
        {modes.map((m) => (
          <label
            key={m.value}
            className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-[var(--db-border)] px-3 py-2.5 text-sm has-[:checked]:border-[var(--db-accent)]"
          >
            <input
              type="radio"
              name="registration-mode"
              value={m.value}
              checked={mode === m.value}
              onChange={() => setMode(m.value)}
              className="mt-0.5"
            />
            <span>
              <span className="block font-medium">{m.label}</span>
              <span className="block text-xs text-[var(--db-text-muted)]">{m.hint}</span>
            </span>
          </label>
        ))}
        {modeSetting?.locked ? (
          <p className="text-xs text-[var(--db-text-muted)]">
            {fill(t.adminLocked, { env: modeSetting.env ?? '' })}
          </p>
        ) : null}
      </fieldset>

      <div>
        <label htmlFor="admin-reg-domains" className="mb-1 block text-sm font-medium">
          {t.adminRegDomainsLabel}
        </label>
        <textarea
          id="admin-reg-domains"
          rows={4}
          value={domains}
          disabled={domainsSetting?.locked || mode !== 'domains'}
          onChange={(e) => setDomains(e.target.value)}
          placeholder="example.org"
          className={`${inputClass} w-full font-mono`}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.adminRegDomainsHelp}</p>
        {domainsSetting?.locked ? (
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">
            {fill(t.adminLocked, { env: domainsSetting.env ?? '' })}
          </p>
        ) : null}
      </div>

      <button
        type="submit"
        className={primaryButtonClass}
        disabled={update.isPending || (modeSetting?.locked && domainsSetting?.locked)}
      >
        {t.save}
      </button>
    </form>
  )
}

/** Who may open an account: invitations only, anybody, or listed e-mail domains. */
export function RegistrationSection() {
  const { t } = useI18n()
  const settings = useAdminSettings()
  if (settings.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (settings.error) return <ErrorNote error={settings.error} />
  return <RegistrationForm items={settings.data ?? []} />
}

export const section: AdminSection = {
  id: 'registration',
  label: 'adminSectionRegistration',
  icon: UserPlus,
  order: 30,
  Component: RegistrationSection,
}
