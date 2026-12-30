import { Link } from '@tanstack/react-router'
import { HeartPulse } from 'lucide-react'
import {
  type KeyboardEvent,
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { describe as describeError } from '../lib/api/errors'
import { type FindingView, useBaseHealth, useHealthActions } from '../lib/api/tableHealth'
import { fill, useI18n } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'
import { AutoIndexSwitch } from './AutoIndexSwitch'
import { HistoryKeep } from './HistoryKeep'
import { FindingItem, JobList } from './TableHealthParts'
import { count, sizeOf } from './tableHealthText'

const SuggestionsTab = lazy(() => import('./SuggestionsTab'))

export type HealthTab = 'health' | 'suggestions'
const healthTabs: readonly HealthTab[] = ['health', 'suggestions']

/** Runs when what is beside it in a Suspense boundary has loaded. */
function Land({ on }: { on: () => void }) {
  useEffect(on, [on])
  return null
}

const classLabel = {
  small: 'healthClassSmall',
  medium: 'healthClassMedium',
  large: 'healthClassLarge',
} as const

/**
 * The health of the tables of a base: one row per table with its records,
 * size, growth and size class, then what DeskDB found with the evidence in
 * words, and the heavy jobs that run on it. Someone with the schema right can
 * apply or dismiss a finding and cancel a job. A person who can act on
 * suggestions finds them on a tab of their own.
 */
export function TableHealthPanel({
  baseId,
  canChange,
  canSuggest = canChange,
  tab,
  onTab,
}: {
  baseId: string
  canChange: boolean
  /** Whether the role can act on any suggestion, so that the tab is offered. */
  canSuggest?: boolean
  tab?: HealthTab
  onTab?: (tab: HealthTab) => void
}) {
  const { t, locale } = useI18n()
  const headingId = useId()
  const health = useBaseHealth(baseId)
  const { apply, dismiss, cancel } = useHealthActions(baseId)
  const [showDismissed, setShowDismissed] = useState(false)
  const pending = apply.isPending || dismiss.isPending || cancel.isPending
  const error = health.error ?? apply.error ?? dismiss.error ?? cancel.error

  const tables = health.data?.tables ?? []
  const [ownTab, setOwnTab] = useState<HealthTab>('health')
  const current: HealthTab = canSuggest ? (tab ?? ownTab) : 'health'
  // Whether the person chose the tab here, as against arriving by a link.
  const chosen = useRef(false)
  const select = (next: HealthTab) => {
    chosen.current = next === 'suggestions' && current !== 'suggestions'
    ;(onTab ?? setOwnTab)(next)
  }
  const suggestions = useSuggestionText()
  const open = tables.reduce(
    (n, table) => n + (table.findings ?? []).filter((f) => f.suggestion && !f.dismissed).length,
    0,
  )
  const section = useRef<HTMLElement>(null)
  // A link to the suggestions lands on them, once they are there: before, the
  // page is too short to scroll to them.
  const land = useCallback(() => {
    if (chosen.current) {
      chosen.current = false
      return
    }
    section.current?.scrollIntoView?.({ block: 'start' })
    document.getElementById(`${headingId}-suggestions`)?.focus({ preventScroll: true })
  }, [headingId])
  const onTabKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    const next = step
      ? healthTabs[(healthTabs.indexOf(current) + step + healthTabs.length) % healthTabs.length]
      : e.key === 'Home'
        ? 'health'
        : e.key === 'End'
          ? 'suggestions'
          : undefined
    if (!next) return
    e.preventDefault()
    select(next)
    document.getElementById(`${headingId}-${next}`)?.focus()
  }
  const baseJobs = health.data?.jobs ?? []

  return (
    <section ref={section} aria-labelledby={headingId} className="mt-8">
      <h2
        id={headingId}
        className="mb-1 flex items-center gap-2 text-sm font-semibold text-[var(--db-text)]"
      >
        <HeartPulse aria-hidden="true" className="h-4 w-4" />
        {t.healthTitle}
      </h2>
      {canSuggest ? (
        <div
          role="tablist"
          aria-labelledby={headingId}
          className="mb-3 flex gap-1 border-b border-[var(--db-border)]"
        >
          {healthTabs.map((id) => (
            <button
              key={id}
              id={`${headingId}-${id}`}
              type="button"
              role="tab"
              aria-selected={current === id}
              aria-controls={`${headingId}-panel`}
              tabIndex={current === id ? 0 : -1}
              onClick={() => select(id)}
              onKeyDown={onTabKey}
              className={`-mb-px min-h-9 border-b-2 px-3 text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)] max-sm:min-h-11 ${
                current === id
                  ? 'border-[var(--db-accent)] text-[var(--db-text)]'
                  : 'border-transparent text-[var(--db-text-muted)] hover:text-[var(--db-text)]'
              }`}
            >
              {id === 'health'
                ? suggestions.tabHealth
                : fill(suggestions.tabSuggestions, { count: open })}
            </button>
          ))}
        </div>
      ) : null}
      <div
        id={`${headingId}-panel`}
        {...(canSuggest ? { role: 'tabpanel', 'aria-labelledby': `${headingId}-${current}` } : {})}
      >
        {current === 'suggestions' ? (
          health.isPending ? (
            <p className="text-sm text-[var(--db-text-muted)]">{t.healthLoading}</p>
          ) : (
            <Suspense fallback={null}>
              <SuggestionsTab baseId={baseId} tables={tables} />
              {tab === 'suggestions' ? <Land on={land} /> : null}
            </Suspense>
          )
        ) : (
          <>
            <p className="mb-3 text-xs text-[var(--db-text-muted)]">{t.healthIntro}</p>
            <AutoIndexSwitch baseId={baseId} canChange={canChange} />
            {error ? (
              <div
                role="alert"
                className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
              >
                {describeError(error)}
              </div>
            ) : null}
            {health.isPending ? (
              <p className="text-sm text-[var(--db-text-muted)]">{t.healthLoading}</p>
            ) : tables.length === 0 ? (
              <p className="text-sm text-[var(--db-text-muted)]">{t.healthNone}</p>
            ) : (
              <div className="overflow-x-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)]">
                <table className="w-full text-left text-sm">
                  <caption className="sr-only">{t.healthTitle}</caption>
                  <thead className="text-xs text-[var(--db-text-muted)]">
                    <tr>
                      <th scope="col" className="px-3 py-2 font-medium">
                        {t.healthColTable}
                      </th>
                      <th scope="col" className="px-3 py-2 text-right font-medium">
                        {t.healthColRecords}
                      </th>
                      <th scope="col" className="px-3 py-2 text-right font-medium">
                        {t.healthColSize}
                      </th>
                      <th scope="col" className="px-3 py-2 font-medium">
                        {t.healthColGrowth}
                      </th>
                      <th scope="col" className="px-3 py-2 font-medium">
                        {t.healthColClass}
                      </th>
                      <th scope="col" className="px-3 py-2 font-medium">
                        {t.healthColFindings}
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {tables.map((table) => {
                      const findings = (table.findings ?? []).filter(
                        (f) => !(canSuggest && f.suggestion) && (showDismissed || !f.dismissed),
                      )
                      const growth =
                        table.growthPerDay !== 0 || table.bytesGrowthPerDay !== 0
                          ? [
                              table.growthPerDay !== 0
                                ? fill(t.healthGrowthRows, {
                                    count: count(table.growthPerDay, locale),
                                  })
                                : '',
                              table.bytesGrowthPerDay !== 0
                                ? fill(t.healthGrowthBytes, {
                                    size: sizeOf(Math.abs(table.bytesGrowthPerDay), locale),
                                  })
                                : '',
                            ]
                              .filter(Boolean)
                              .join(', ')
                          : t.healthGrowthNone
                      return (
                        <tr
                          key={table.tableId}
                          className="border-t border-[var(--db-border-subtle)] align-top"
                        >
                          <th scope="row" className="px-3 py-2 font-medium">
                            <Link
                              to="/bases/$baseId/tables/$tableId"
                              params={{ baseId, tableId: table.tableId }}
                              className="hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                            >
                              {table.name}
                            </Link>
                            <HistoryKeep
                              baseId={baseId}
                              tableId={table.tableId}
                              canChange={canChange}
                            />
                          </th>
                          <td className="px-3 py-2 text-right tabular-nums">
                            {fill(t.healthRecordsApprox, {
                              count: count(table.rows, locale),
                            })}
                          </td>
                          <td className="px-3 py-2 text-right tabular-nums">
                            {sizeOf(table.totalBytes, locale)}
                            <span className="block text-xs text-[var(--db-text-muted)]">
                              {fill(t.healthSizeParts, {
                                indexes: sizeOf(table.indexBytes, locale),
                                toast: sizeOf(table.toastBytes, locale),
                              })}
                            </span>
                          </td>
                          <td className="px-3 py-2">
                            {growth}
                            {table.sampledSince ? (
                              <span className="block text-xs text-[var(--db-text-muted)]">
                                {fill(t.healthChanges, {
                                  inserts: count(table.inserts, locale),
                                  updates: count(table.updates, locale),
                                  deletes: count(table.deletes, locale),
                                  since: new Date(table.sampledSince).toLocaleDateString(locale),
                                })}
                              </span>
                            ) : null}
                          </td>
                          <td className="px-3 py-2">{t[classLabel[table.sizeClass]]}</td>
                          <td className="min-w-72 px-3 py-2">
                            {findings.length === 0 ? (
                              <span className="text-[var(--db-text-muted)]">
                                {t.healthNoFindings}
                              </span>
                            ) : (
                              <ul className="space-y-1.5">
                                {findings.map((f: FindingView) => (
                                  <FindingItem
                                    key={`${f.kind}/${(f.fields ?? []).map((x) => x.id).join(',')}`}
                                    finding={f}
                                    tableName={table.name}
                                    canAct={canChange}
                                    pending={pending}
                                    onApply={(finding) =>
                                      apply.mutate({
                                        tableId: table.tableId,
                                        kind: finding.kind,
                                        fieldIds: (finding.fields ?? []).map((x) => x.id),
                                      })
                                    }
                                    onDismiss={(finding) =>
                                      dismiss.mutate({ tableId: table.tableId, kind: finding.kind })
                                    }
                                  />
                                ))}
                              </ul>
                            )}
                            {(table.jobs ?? []).length > 0 ? (
                              <div className="mt-2">
                                <JobList
                                  jobs={table.jobs ?? []}
                                  canCancel={canChange}
                                  pending={pending}
                                  onCancel={(job) => cancel.mutate(job.id)}
                                />
                              </div>
                            ) : null}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
            {baseJobs.length > 0 ? (
              <div className="mt-3 space-y-1.5">
                <h3 className="text-xs font-semibold">{t.healthJobs}</h3>
                <JobList
                  jobs={baseJobs}
                  canCancel={canChange}
                  pending={pending}
                  onCancel={(job) => cancel.mutate(job.id)}
                />
              </div>
            ) : null}
            {tables.some((table) =>
              (table.findings ?? []).some((f) => f.dismissed && !(canSuggest && f.suggestion)),
            ) ? (
              <label className="mt-3 flex items-center gap-2 text-xs text-[var(--db-text-muted)]">
                <input
                  type="checkbox"
                  checked={showDismissed}
                  onChange={(e) => setShowDismissed(e.target.checked)}
                />
                {t.healthShowDismissed}
              </label>
            ) : null}
          </>
        )}
      </div>
    </section>
  )
}
