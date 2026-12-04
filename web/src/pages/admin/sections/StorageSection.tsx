import { HardDrive } from 'lucide-react'
import { useAdminStorage } from '../../../lib/api/adminOps'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, formatBytes } from '../shared'

const th = 'px-3 py-2 font-medium'

/** Database size, what each workspace takes, and the largest bases. */
export function StorageSection() {
  const { t, locale } = useI18n()
  const storage = useAdminStorage()
  if (storage.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (storage.error || !storage.data) return <ErrorNote error={storage.error} />
  const { databaseBytes, workspaceTotal } = storage.data
  const workspaces = storage.data.workspaces ?? []
  const bases = storage.data.largestBases ?? []
  const bytes = (n: number) => formatBytes(n, locale)

  return (
    <div className="space-y-6">
      <p className="text-sm">
        <span className="text-[var(--db-text-muted)]">{t.opsStorageDatabase}: </span>
        <strong>{bytes(databaseBytes)}</strong>
      </p>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.opsStorageWorkspaces}</h3>
        {workspaces.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.opsStorageNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.opsStorageWorkspaces}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.name}
                  </th>
                  <th scope="col" className={th}>
                    {t.adminWsBases}
                  </th>
                  <th scope="col" className={th}>
                    {t.opsStorageData}
                  </th>
                  <th scope="col" className={th}>
                    {t.opsStorageAttachments}
                  </th>
                </tr>
              </thead>
              <tbody>
                {workspaces.map((w) => (
                  <tr key={w.id} className="border-t border-[var(--db-border-subtle)]">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {w.name}
                    </th>
                    <td className="px-3 py-2 tabular-nums">{w.bases}</td>
                    <td className="px-3 py-2 tabular-nums">{bytes(w.dataBytes)}</td>
                    <td className="px-3 py-2 tabular-nums">{bytes(w.attachmentBytes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {workspaceTotal > workspaces.length ? (
          <p className="text-xs text-[var(--db-text-muted)]">
            {fill(t.opsStorageTruncated, { shown: workspaces.length, total: workspaceTotal })}
          </p>
        ) : null}
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.opsStorageLargest}</h3>
        {bases.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.opsStorageNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.opsStorageLargest}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.opsStorageBase}
                  </th>
                  <th scope="col" className={th}>
                    {t.adminSectionWorkspaces}
                  </th>
                  <th scope="col" className={th}>
                    {t.opsStorageData}
                  </th>
                </tr>
              </thead>
              <tbody>
                {bases.map((b) => (
                  <tr key={b.id} className="border-t border-[var(--db-border-subtle)]">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {b.name}
                      {b.trashed ? (
                        <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                          ({t.opsStorageTrashed})
                        </span>
                      ) : null}
                    </th>
                    <td className="px-3 py-2">{b.workspaceName}</td>
                    <td className="px-3 py-2 tabular-nums">{bytes(b.dataBytes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'storage',
  label: 'opsSectionStorage',
  icon: HardDrive,
  order: 80,
  Component: StorageSection,
}
