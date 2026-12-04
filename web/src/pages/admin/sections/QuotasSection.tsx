import { Gauge } from 'lucide-react'
import { useId, useState } from 'react'
import { Modal } from '../../../components/Modal'
import { useToast } from '../../../components/Toast'
import {
  type InstanceSetting,
  type QuotaOverride,
  settingValue,
  useAdminSettings,
  useAdminWorkspaces,
  useSetWorkspaceQuota,
  useUpdateAdminSettings,
  type WorkspaceEntry,
} from '../../../lib/api/admin'
import { fill, useI18n } from '../../../lib/i18n'
import { useDebouncedValue } from '../../../lib/useDebouncedValue'
import type { AdminSection } from '../registry'
import {
  buttonClass,
  ErrorNote,
  formatBytes,
  inputClass,
  Pager,
  primaryButtonClass,
} from '../shared'

const BASES = 'quota.default_bases'
const BYTES = 'quota.default_attachment_bytes'
const OWNED = 'quota.workspaces_per_user'
const MB = 1024 * 1024

/** A number field's text as a whole number of at least 0, or undefined when blank or invalid. */
function wholeNumber(text: string): number | undefined {
  const n = Number(text.trim())
  return text.trim() !== '' && Number.isInteger(n) && n >= 0 ? n : undefined
}

function DefaultsForm({ items }: { items: readonly InstanceSetting[] }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminSettings()
  const bases = settingValue<number>(items, BASES) ?? 0
  const bytes = settingValue<number>(items, BYTES) ?? 0
  const owned = settingValue<number>(items, OWNED) ?? 0
  const [basesText, setBasesText] = useState(bases > 0 ? String(bases) : '')
  const [mbText, setMbText] = useState(bytes > 0 ? String(Math.round(bytes / MB)) : '')
  const [ownedText, setOwnedText] = useState(owned > 0 ? String(owned) : '')
  const basesId = useId()
  const mbId = useId()
  const ownedId = useId()

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    update.mutate(
      {
        [BASES]: wholeNumber(basesText) ?? 0,
        [BYTES]: (wholeNumber(mbText) ?? 0) * MB,
        [OWNED]: wholeNumber(ownedText) ?? 0,
      },
      { onSuccess: () => notify(t.adminSaved) },
    )
  }

  return (
    <form onSubmit={submit} className="max-w-xl space-y-3">
      <div>
        <h3 className="text-sm font-semibold">{t.adminQuotaDefaults}</h3>
        <p className="text-xs text-[var(--db-text-muted)]">{t.adminQuotaDefaultsHint}</p>
      </div>
      <ErrorNote error={update.error} />
      <div className="flex flex-wrap gap-4">
        <div>
          <label htmlFor={basesId} className="mb-1 block text-sm font-medium">
            {t.adminQuotaBases}
          </label>
          <input
            id={basesId}
            type="number"
            min={0}
            value={basesText}
            placeholder={t.adminQuotaNoLimit}
            onChange={(e) => setBasesText(e.target.value)}
            className={`${inputClass} w-40`}
          />
        </div>
        <div>
          <label htmlFor={mbId} className="mb-1 block text-sm font-medium">
            {t.adminQuotaStorage}
          </label>
          <input
            id={mbId}
            type="number"
            min={0}
            value={mbText}
            placeholder={t.adminQuotaNoLimit}
            onChange={(e) => setMbText(e.target.value)}
            className={`${inputClass} w-40`}
          />
        </div>
        <div>
          <label htmlFor={ownedId} className="mb-1 block text-sm font-medium">
            {t.adminQuotaWorkspacesPerUser}
          </label>
          <input
            id={ownedId}
            type="number"
            min={0}
            value={ownedText}
            placeholder={t.adminQuotaNoLimit}
            onChange={(e) => setOwnedText(e.target.value)}
            className={`${inputClass} w-40`}
          />
        </div>
      </div>
      <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
        {t.save}
      </button>
    </form>
  )
}

type Mode = 'default' | 'unlimited' | 'limit'

function modeOf(value: number | undefined): Mode {
  return value === undefined ? 'default' : value === -1 ? 'unlimited' : 'limit'
}

/** One limit of a workspace: the default, unlimited, or a number. */
function LimitField({
  label,
  mode,
  amount,
  unit,
  onMode,
  onAmount,
}: {
  label: string
  mode: Mode
  amount: string
  unit: string
  onMode: (m: Mode) => void
  onAmount: (text: string) => void
}) {
  const { t } = useI18n()
  const id = useId()
  return (
    <div>
      <label htmlFor={id} className="mb-1 block text-sm font-medium">
        {label}
      </label>
      <div className="flex items-center gap-2">
        <select
          id={id}
          value={mode}
          onChange={(e) => onMode(e.target.value as Mode)}
          className={inputClass}
        >
          <option value="default">{t.adminQuotaInherit}</option>
          <option value="unlimited">{t.adminQuotaUnlimited}</option>
          <option value="limit">{t.adminQuotaLimit}</option>
        </select>
        {mode === 'limit' ? (
          <>
            <input
              type="number"
              min={0}
              aria-label={`${label} (${unit})`}
              value={amount}
              onChange={(e) => onAmount(e.target.value)}
              className={`${inputClass} w-28`}
            />
            <span className="text-xs text-[var(--db-text-muted)]">{unit}</span>
          </>
        ) : null}
      </div>
    </div>
  )
}

function WorkspaceLimits({
  workspace,
  onClose,
}: {
  workspace: WorkspaceEntry
  onClose: () => void
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const save = useSetWorkspaceQuota()
  const own = workspace.override
  const [basesMode, setBasesMode] = useState(modeOf(own.maxBases))
  const [basesText, setBasesText] = useState(
    own.maxBases !== undefined && own.maxBases >= 0 ? String(own.maxBases) : '',
  )
  const [storageMode, setStorageMode] = useState(modeOf(own.maxAttachmentBytes))
  const [mbText, setMbText] = useState(
    own.maxAttachmentBytes !== undefined && own.maxAttachmentBytes >= 0
      ? String(Math.round(own.maxAttachmentBytes / MB))
      : '',
  )
  const limit = (mode: Mode, amount: number | undefined): number | undefined =>
    mode === 'default' ? undefined : mode === 'unlimited' ? -1 : (amount ?? 0)

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const mb = wholeNumber(mbText)
    const limits: QuotaOverride = {
      maxBases: limit(basesMode, wholeNumber(basesText)),
      maxAttachmentBytes: limit(storageMode, mb === undefined ? undefined : mb * MB),
    }
    save.mutate(
      { workspaceId: workspace.id, limits },
      {
        onSuccess: () => {
          notify(t.adminSaved)
          onClose()
        },
      },
    )
  }

  return (
    <form onSubmit={submit} className="space-y-4">
      <ErrorNote error={save.error} />
      <LimitField
        label={t.adminQuotaBases}
        mode={basesMode}
        amount={basesText}
        unit={t.adminWsBases}
        onMode={setBasesMode}
        onAmount={setBasesText}
      />
      <LimitField
        label={t.adminQuotaStorage}
        mode={storageMode}
        amount={mbText}
        unit="MB"
        onMode={setStorageMode}
        onAmount={setMbText}
      />
      <p className="text-xs text-[var(--db-text-muted)]">{t.adminQuotaNote}</p>
      <div className="flex justify-end gap-2">
        <button type="button" className={buttonClass} onClick={onClose}>
          {t.cancel}
        </button>
        <button type="submit" className={primaryButtonClass} disabled={save.isPending}>
          {t.save}
        </button>
      </div>
    </form>
  )
}

/** Per-workspace limits for bases and attachment storage, and the defaults. */
export function QuotasSection() {
  const { t, locale } = useI18n()
  const settings = useAdminSettings()
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const [editing, setEditing] = useState<WorkspaceEntry | null>(null)
  const term = useDebouncedValue(search.trim(), 250)
  const workspaces = useAdminWorkspaces(term, offset)
  const items = workspaces.data?.items ?? []
  const number = new Intl.NumberFormat(locale)

  const basesCell = (w: WorkspaceEntry) =>
    fill(t.adminQuotaUsed, {
      used: number.format(w.usage.bases),
      limit:
        w.effective.maxBases === undefined
          ? t.adminQuotaNoLimit
          : number.format(w.effective.maxBases),
    })
  const storageCell = (w: WorkspaceEntry) =>
    fill(t.adminQuotaUsed, {
      used: formatBytes(w.usage.attachmentBytes, locale),
      limit:
        w.effective.maxAttachmentBytes === undefined
          ? t.adminQuotaNoLimit
          : formatBytes(w.effective.maxAttachmentBytes, locale),
    })

  return (
    <div className="space-y-6">
      {settings.isPending ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : settings.error ? (
        <ErrorNote error={settings.error} />
      ) : (
        <DefaultsForm key={JSON.stringify(settings.data)} items={settings.data ?? []} />
      )}

      <div className="space-y-3">
        <h3 className="text-sm font-semibold">{t.adminQuotaWorkspaces}</h3>
        <div>
          <label htmlFor="admin-quota-search" className="mb-1 block text-sm font-medium">
            {t.adminWorkspacesSearch}
          </label>
          <input
            id="admin-quota-search"
            type="search"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value)
              setOffset(0)
            }}
            className={`${inputClass} w-full max-w-sm`}
          />
        </div>
        <ErrorNote error={workspaces.error} />
        {workspaces.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
        ) : items.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.adminWorkspacesNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.adminQuotaWorkspaces}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.name}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.adminWsBases}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.adminWsStorage}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    <span className="sr-only">{t.adminUserActions}</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((w) => (
                  <tr key={w.id} className="border-t border-[var(--db-border-subtle)]">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {w.name}
                    </th>
                    <td className="px-3 py-2">{basesCell(w)}</td>
                    <td className="px-3 py-2">{storageCell(w)}</td>
                    <td className="px-3 py-2 text-right">
                      <button
                        type="button"
                        className={buttonClass}
                        aria-label={fill(t.adminQuotaEdit, { name: w.name })}
                        onClick={() => setEditing(w)}
                      >
                        {t.adminQuotaEditShort}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <Pager offset={offset} total={workspaces.data?.total ?? 0} onChange={setOffset} />
      </div>

      <Modal
        open={editing !== null}
        onClose={() => setEditing(null)}
        title={editing ? fill(t.adminQuotaEdit, { name: editing.name }) : ''}
        closeLabel={t.close}
      >
        {editing ? (
          <WorkspaceLimits key={editing.id} workspace={editing} onClose={() => setEditing(null)} />
        ) : null}
      </Modal>
    </div>
  )
}

export const section: AdminSection = {
  id: 'quotas',
  label: 'adminSectionQuotas',
  icon: Gauge,
  order: 40,
  Component: QuotasSection,
}
