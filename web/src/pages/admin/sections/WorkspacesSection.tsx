import { Building2 } from 'lucide-react'
import { useState } from 'react'
import { useAdminWorkspaces } from '../../../lib/api/admin'
import { useI18n } from '../../../lib/i18n'
import { useDebouncedValue } from '../../../lib/useDebouncedValue'
import type { AdminSection } from '../registry'
import { ErrorNote, formatBytes, inputClass, Pager } from '../shared'

/** Workspaces with their owner, members and what they hold. */
export function WorkspacesSection() {
  const { t, locale } = useI18n()
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const term = useDebouncedValue(search.trim(), 250)
  const workspaces = useAdminWorkspaces(term, offset)
  const items = workspaces.data?.items ?? []
  const number = new Intl.NumberFormat(locale)

  return (
    <div className="space-y-4">
      <div>
        <label htmlFor="admin-workspace-search" className="mb-1 block text-sm font-medium">
          {t.adminWorkspacesSearch}
        </label>
        <input
          id="admin-workspace-search"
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
            <caption className="sr-only">{t.adminSectionWorkspaces}</caption>
            <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
              <tr>
                {[
                  t.name,
                  t.adminWsOwner,
                  t.adminWsMembers,
                  t.adminWsBases,
                  t.adminWsRecords,
                  t.adminWsStorage,
                ].map((label) => (
                  <th key={label} scope="col" className="px-3 py-2 font-medium">
                    {label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {items.map((w) => (
                <tr key={w.id} className="border-t border-[var(--db-border-subtle)]">
                  <th scope="row" className="px-3 py-2 font-medium">
                    {w.name}
                  </th>
                  <td className="px-3 py-2 text-xs text-[var(--db-text-muted)]">
                    {w.owner ? `${w.owner.name} (${w.owner.email})` : '—'}
                  </td>
                  <td className="px-3 py-2">{number.format(w.memberCount)}</td>
                  <td className="px-3 py-2">{number.format(w.usage.bases)}</td>
                  <td className="px-3 py-2">{number.format(w.usage.records)}</td>
                  <td className="px-3 py-2">{formatBytes(w.usage.attachmentBytes, locale)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Pager offset={offset} total={workspaces.data?.total ?? 0} onChange={setOffset} />
    </div>
  )
}

export const section: AdminSection = {
  id: 'workspaces',
  label: 'adminSectionWorkspaces',
  icon: Building2,
  order: 20,
  Component: WorkspacesSection,
}
