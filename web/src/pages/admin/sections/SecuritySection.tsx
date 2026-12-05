import { ShieldCheck } from 'lucide-react'
import { useId, useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  settingValue,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, inputClass, primaryButtonClass } from '../shared'

// M5-S11 admin sign-in defaults.
const SECOND_FACTOR = 'security.admin_second_factor'
const IDLE_HOURS = 'security.admin_session_idle_hours'
const BREACH = 'security.breached_password_check'
const CONTACT = 'security.contact'
const LANGUAGES = 'security.preferred_languages'

function SecurityForm({ items }: { items: readonly InstanceSetting[] }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminSettings()
  const [requireFactor, setRequireFactor] = useState(
    settingValue<boolean>(items, SECOND_FACTOR) ?? true,
  )
  const [idle, setIdle] = useState(String(settingValue<number>(items, IDLE_HOURS) ?? 12))
  const [breach, setBreach] = useState(settingValue<boolean>(items, BREACH) ?? false)
  const [contact, setContact] = useState(settingValue<string>(items, CONTACT) ?? '')
  const [languages, setLanguages] = useState(
    (settingValue<string[]>(items, LANGUAGES) ?? []).join(', '),
  )
  const ids = useId()
  const locked = (key: string) => items.find((s) => s.key === key)?.locked ?? false

  const submit = (e?: React.FormEvent) => {
    e?.preventDefault()
    const values: Record<string, unknown> = {}
    if (!locked(SECOND_FACTOR)) values[SECOND_FACTOR] = requireFactor
    if (!locked(IDLE_HOURS)) values[IDLE_HOURS] = Number(idle) || 12
    if (!locked(BREACH)) values[BREACH] = breach
    if (!locked(CONTACT)) values[CONTACT] = contact.trim()
    if (!locked(LANGUAGES)) {
      values[LANGUAGES] = languages
        .split(/[\s,;]+/)
        .map((l) => l.trim())
        .filter(Boolean)
    }
    update.mutate(values, { onSuccess: () => notify(t.adminSaved) })
  }

  return (
    <form onSubmit={submit} className="max-w-xl space-y-5">
      <p className="text-sm text-[var(--db-text-muted)]">{t.adminSecIntro}</p>
      <ErrorNote error={update.error} onRetry={() => submit()} />

      <div>
        <label className="flex items-start gap-2.5 text-sm font-medium">
          <input
            type="checkbox"
            checked={requireFactor}
            disabled={locked(SECOND_FACTOR)}
            onChange={(e) => setRequireFactor(e.target.checked)}
            className="mt-0.5"
          />
          <span>
            {t.adminSecAdminFactor}
            <span className="block text-xs font-normal text-[var(--db-text-muted)]">
              {t.adminSecAdminFactorHint}
            </span>
          </span>
        </label>
      </div>

      <div>
        <label htmlFor={`${ids}-idle`} className="mb-1 block text-sm font-medium">
          {t.adminSecIdle}
        </label>
        <input
          id={`${ids}-idle`}
          type="number"
          min={1}
          max={720}
          value={idle}
          disabled={locked(IDLE_HOURS)}
          onChange={(e) => setIdle(e.target.value)}
          className={`${inputClass} w-28`}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.adminSecIdleHint}</p>
      </div>

      <div>
        <label className="flex items-start gap-2.5 text-sm font-medium">
          <input
            type="checkbox"
            checked={breach}
            disabled={locked(BREACH)}
            onChange={(e) => setBreach(e.target.checked)}
            className="mt-0.5"
          />
          <span>
            {t.adminSecBreach}
            <span className="block text-xs font-normal text-[var(--db-text-muted)]">
              {t.adminSecBreachHint}
            </span>
          </span>
        </label>
      </div>

      <div>
        <label htmlFor={`${ids}-contact`} className="mb-1 block text-sm font-medium">
          {t.adminSecContact}
        </label>
        <input
          id={`${ids}-contact`}
          type="text"
          value={contact}
          placeholder="security@example.org"
          disabled={locked(CONTACT)}
          onChange={(e) => setContact(e.target.value)}
          className={`${inputClass} w-full`}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.adminSecContactHint}</p>
      </div>

      <div>
        <label htmlFor={`${ids}-languages`} className="mb-1 block text-sm font-medium">
          {t.adminSecLanguages}
        </label>
        <input
          id={`${ids}-languages`}
          type="text"
          value={languages}
          placeholder="en, de"
          disabled={locked(LANGUAGES)}
          onChange={(e) => setLanguages(e.target.value)}
          className={`${inputClass} w-full`}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.adminSecLanguagesHint}</p>
      </div>

      <div className="flex items-center gap-4">
        <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
          {t.save}
        </button>
        {settingValue<string>(items, CONTACT) ? (
          <a
            href="/.well-known/security.txt"
            target="_blank"
            rel="noreferrer"
            className="text-sm text-[var(--db-accent)] underline"
          >
            {t.adminSecViewTxt}
          </a>
        ) : null}
      </div>
    </form>
  )
}

/** The sign-in rules of instance admins and passwords, and the security contact. */
export function SecuritySection() {
  const { t } = useI18n()
  const settings = useAdminSettings()
  if (settings.isPending) {
    return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  }
  if (settings.error) return <ErrorNote error={settings.error} />
  return <SecurityForm key={JSON.stringify(settings.data)} items={settings.data ?? []} />
}

export const section: AdminSection = {
  id: 'security',
  label: 'adminSectionSecurity',
  icon: ShieldCheck,
  order: 45,
  Component: SecuritySection,
}
