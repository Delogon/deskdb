import { ListChecks } from 'lucide-react'
import { useState } from 'react'
import { JOBS_PAGE_SIZE, useAdminJobs, useJobAction } from '../../../lib/api/adminOps'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote, inputClass } from '../shared'

type Filter = '' | 'failed' | 'dead'

const stateLabels: Record<string, keyof Messages> = {
  queued: 'opsStateQueued',
  running: 'opsStateRunning',
  failed: 'opsStateFailed',
  dead: 'opsStateDead',
  done: 'opsStateDone',
  skipped: 'opsStateSkipped',
}

/** Counts by kind and state, and the jobs that need a person. */
export function JobsSection() {
  const { t, locale } = useI18n()
  const [filter, setFilter] = useState<Filter>('')
  const [offset, setOffset] = useState(0)
  const jobs = useAdminJobs(filter, offset)
  const action = useJobAction()
  const stateText = (state: string) => (stateLabels[state] ? t[stateLabels[state]] : state)
  const counts = jobs.data?.counts ?? []
  const items = jobs.data?.items ?? []
  const total = jobs.data?.total ?? 0
  const when = (iso: string) => new Date(iso).toLocaleString(locale)

  return (
    <div className="space-y-6">
      <ErrorNote error={jobs.error ?? action.error} />
      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t.opsJobsCounts}</h3>
        {jobs.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
        ) : counts.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.opsJobsNoCounts}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.opsJobsCounts}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsKind}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsState}
                  </th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">
                    #
                  </th>
                </tr>
              </thead>
              <tbody>
                {counts.map((c) => (
                  <tr
                    key={`${c.kind}/${c.state}`}
                    className="border-t border-[var(--db-border-subtle)]"
                  >
                    <th scope="row" className="px-3 py-2 font-mono text-xs font-medium">
                      {c.kind}
                    </th>
                    <td className="px-3 py-2">{stateText(c.state)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{c.count}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <h3 className="text-sm font-semibold">{t.opsJobsProblems}</h3>
          <div>
            <label htmlFor="admin-jobs-filter" className="mr-2 text-sm">
              {t.opsJobsFilter}
            </label>
            <select
              id="admin-jobs-filter"
              className={inputClass}
              value={filter}
              onChange={(e) => {
                setFilter(e.target.value as Filter)
                setOffset(0)
              }}
            >
              <option value="">{t.opsJobsFilterAll}</option>
              <option value="failed">{t.opsJobsFilterFailed}</option>
              <option value="dead">{t.opsJobsFilterDead}</option>
            </select>
          </div>
        </div>
        {items.length === 0 && !jobs.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.opsJobsNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.opsJobsProblems}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsKind}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsState}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsAttempts}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.opsJobsError}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    <span className="sr-only">{t.adminUserActions}</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {items.map((j) => (
                  <tr key={j.id} className="border-t border-[var(--db-border-subtle)] align-top">
                    <th scope="row" className="px-3 py-2 font-mono text-xs font-medium">
                      {j.kind}
                    </th>
                    <td className="px-3 py-2">{stateText(j.state)}</td>
                    <td className="px-3 py-2 tabular-nums">
                      {j.attempts} / {j.maxAttempts}
                    </td>
                    <td className="max-w-md px-3 py-2">
                      <div className="break-words">{j.lastError}</div>
                      <div className="text-xs text-[var(--db-text-muted)]">{when(j.runAt)}</div>
                    </td>
                    <td className="space-x-2 whitespace-nowrap px-3 py-2 text-right">
                      <button
                        type="button"
                        className={buttonClass}
                        disabled={action.isPending}
                        aria-label={fill(t.opsJobsRetryLabel, { kind: j.kind })}
                        onClick={() => action.mutate({ kind: 'retry', id: j.id })}
                      >
                        {t.opsJobsRetry}
                      </button>
                      <button
                        type="button"
                        className={buttonClass}
                        disabled={action.isPending}
                        aria-label={fill(t.opsJobsDiscardLabel, { kind: j.kind })}
                        onClick={() => {
                          if (window.confirm(t.opsJobsDiscardConfirm)) {
                            action.mutate({ kind: 'discard', id: j.id })
                          }
                        }}
                      >
                        {t.opsJobsDiscard}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {total > JOBS_PAGE_SIZE ? (
          <div className="flex justify-end gap-2">
            <button
              type="button"
              className={buttonClass}
              disabled={offset <= 0}
              onClick={() => setOffset(Math.max(0, offset - JOBS_PAGE_SIZE))}
            >
              {t.adminPrevious}
            </button>
            <button
              type="button"
              className={buttonClass}
              disabled={offset + JOBS_PAGE_SIZE >= total}
              onClick={() => setOffset(offset + JOBS_PAGE_SIZE)}
            >
              {t.adminNext}
            </button>
          </div>
        ) : null}
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'jobs',
  label: 'opsSectionJobs',
  icon: ListChecks,
  order: 60,
  Component: JobsSection,
}
