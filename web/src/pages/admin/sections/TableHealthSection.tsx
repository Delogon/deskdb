import { HeartPulse } from 'lucide-react'
import { FindingItem, JobList } from '../../../components/TableHealthParts'
import { count, sizeOf } from '../../../components/tableHealthText'
import {
  type AdminOverview,
  useAdminTableHealth,
  useCancelAdminJob,
} from '../../../lib/api/tableHealth'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote } from '../shared'

const th = 'px-3 py-2 font-medium'

type Row = AdminOverview['largest'][number]

/** The tables of the instance by size, the findings that need attention, and the heavy jobs. */
export function TableHealthSection() {
  const { t, locale } = useI18n()
  const overview = useAdminTableHealth()
  const cancel = useCancelAdminJob()
  if (overview.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (overview.error || !overview.data) return <ErrorNote error={overview.error} />
  const data = overview.data
  const largest = data.largest ?? []
  const attention = data.attention ?? []
  const jobs = data.jobs ?? []
  const appDatabases = data.appDatabases ?? []
  // A size of 0 is a database that was not measured yet.
  const bytes = (n: number) => (n > 0 ? sizeOf(n, locale) : '–')

  const sizeTable = (rows: Row[], caption: string) => (
    <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
      <table className="w-full text-left text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
          <tr>
            <th scope="col" className={th}>
              {t.healthColTable}
            </th>
            <th scope="col" className={th}>
              {t.healthColBase}
            </th>
            <th scope="col" className={`${th} text-right`}>
              {t.healthColRecords}
            </th>
            <th scope="col" className={`${th} text-right`}>
              {t.healthColSize}
            </th>
            <th scope="col" className={th}>
              {t.healthColClass}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.tableId} className="border-t border-[var(--db-border-subtle)]">
              <th scope="row" className="px-3 py-2 font-medium">
                {r.name}
              </th>
              <td className="px-3 py-2">{r.baseName}</td>
              <td className="px-3 py-2 text-right tabular-nums">
                {fill(t.healthRecordsApprox, { count: count(r.rows, locale) })}
              </td>
              <td className="px-3 py-2 text-right tabular-nums">{sizeOf(r.totalBytes, locale)}</td>
              <td className="px-3 py-2">
                {
                  {
                    small: t.healthClassSmall,
                    medium: t.healthClassMedium,
                    large: t.healthClassLarge,
                  }[r.sizeClass]
                }
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )

  return (
    <div className="space-y-6">
      <ErrorNote error={cancel.error} />
      <p className="text-sm text-[var(--db-text-muted)]">
        {fill(t.healthAdminTables, {
          count: count(data.tables, locale),
          size: sizeOf(data.totalBytes, locale),
          largeRows: count(data.largeRows, locale),
        })}
      </p>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.healthAdminAttention}</h3>
        {attention.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.healthAdminNoAttention}</p>
        ) : (
          <ul className="space-y-3">
            {attention.map((r) => (
              <li key={r.tableId}>
                <p className="mb-1 text-sm font-medium">
                  {r.name}{' '}
                  <span className="font-normal text-[var(--db-text-muted)]">· {r.baseName}</span>
                </p>
                <ul className="space-y-1.5">
                  {(r.findings ?? [])
                    .filter((f) => f.severity === 'attention' && !f.dismissed)
                    .map((f) => (
                      <FindingItem
                        key={f.kind}
                        finding={f}
                        tableName={r.name}
                        canAct={false}
                        pending={false}
                      />
                    ))}
                </ul>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.healthAdminJobs}</h3>
        {jobs.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.healthAdminNoJobs}</p>
        ) : (
          <JobList
            jobs={jobs}
            canCancel
            pending={cancel.isPending}
            onCancel={(job) => cancel.mutate(job.id)}
          />
        )}
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.healthAdminLargest}</h3>
        {sizeTable(largest, t.healthAdminLargest)}
      </section>

      {appDatabases.length > 0 && (
        <section className="space-y-2">
          <h3 className="text-sm font-semibold">{t.healthAdminAppDatabases}</h3>
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.healthAdminAppDatabases}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className={th}>
                    {t.healthColDatabase}
                  </th>
                  <th scope="col" className={`${th} text-right`}>
                    {t.healthColSize}
                  </th>
                  <th scope="col" className={`${th} text-right`}>
                    {t.healthColLimit}
                  </th>
                  <th scope="col" className={`${th} text-right`}>
                    {t.healthColSizeGrowth}
                  </th>
                </tr>
              </thead>
              <tbody>
                {appDatabases.map((d) => (
                  <tr key={d.name} className="border-t border-[var(--db-border-subtle)]">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {d.database}
                    </th>
                    <td className="px-3 py-2 text-right tabular-nums">{bytes(d.sizeBytes)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">
                      {d.sizeLimitBytes > 0 ? sizeOf(d.sizeLimitBytes, locale) : t.healthNoLimit}
                    </td>
                    <td className="px-3 py-2 text-right tabular-nums">
                      {d.bytesGrowthPerDay < 0 ? '−' : ''}
                      {sizeOf(Math.abs(d.bytesGrowthPerDay), locale)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </div>
  )
}

export const section: AdminSection = {
  id: 'table-health',
  label: 'healthAdminSection',
  icon: HeartPulse,
  order: 82, // after Storage (80), before the disk guard (85)
  Component: TableHealthSection,
}
