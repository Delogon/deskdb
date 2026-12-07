import { Link } from '@tanstack/react-router'
import { ApiError, describe as describeError, missing } from '../../lib/api/errors'
import { SLOW_LIST_PROBLEM } from '../../lib/api/largeTable'
import { useI18n } from '../../lib/i18n'
import type { ViewContext } from './viewContext'
import type { viewRegistry } from './viewRegistry'

/** What the table area shows while there is nothing to show yet: a grid of grey bars. */
function Skeleton() {
  const { t } = useI18n()
  return (
    <output className="flex h-full flex-col bg-[var(--db-surface)]" aria-busy="true">
      <span className="sr-only">{t.loading}</span>
      <div className="flex h-9 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]">
        <div className="w-16 shrink-0 border-r border-[var(--db-border)]" />
        {[0, 1, 2, 3].map((colIdx) => (
          <div
            key={colIdx}
            className="flex w-44 shrink-0 items-center border-r border-[var(--db-border)] px-3"
          >
            <div className="h-3 w-24 rounded bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
          </div>
        ))}
      </div>
      {[0, 1, 2, 3, 4, 5].map((rowIdx) => (
        <div key={rowIdx} className="flex h-9 border-b border-[var(--db-border-subtle)]">
          <div className="flex w-16 shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] text-xs text-[var(--db-text-muted)]/40">
            {rowIdx + 1}
          </div>
          {[0, 1, 2, 3].map((colIdx) => (
            <div
              key={colIdx}
              className="flex w-44 shrink-0 items-center border-r border-[var(--db-border-subtle)] px-3"
            >
              <div className="h-3 w-28 rounded bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
            </div>
          ))}
        </div>
      ))}
    </output>
  )
}

function LoadFailure({
  baseId,
  tableError,
  recordsError,
}: {
  baseId: string
  tableError: unknown
  recordsError: unknown
}) {
  const { t } = useI18n()
  return (
    <div className="p-6">
      <div
        role="alert"
        className="rounded-xl border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
      >
        {describeError(tableError ?? recordsError)}
        {recordsError instanceof ApiError && recordsError.type === SLOW_LIST_PROBLEM ? (
          <>
            {' '}
            <Link
              to="/bases/$baseId"
              params={{ baseId }}
              className="font-medium underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.largeSlowOpenHealth}
            </Link>
          </>
        ) : null}
      </div>
      {tableError && missing(tableError) ? (
        <p className="mt-3 text-sm text-[var(--db-text-muted)]">
          {t.tableUnavailable}{' '}
          <Link
            to="/bases/$baseId"
            params={{ baseId }}
            className="rounded font-medium text-[var(--db-accent)] underline underline-offset-2 hover:no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.backToOverview}
          </Link>
        </p>
      ) : null}
    </div>
  )
}

/** The records of the open view in the shape its kind gives them, or why there are none yet. */
export function ViewBody({
  baseId,
  tableLoaded,
  tableError,
  tablePending,
  recordsPending,
  recordsError,
  routeViewId,
  kind,
  ctx,
}: {
  baseId: string
  /** The table's data has arrived. */
  tableLoaded: boolean
  tableError: unknown
  tablePending: boolean
  /** The view lists records and they have not arrived. */
  recordsPending: boolean
  recordsError: unknown
  routeViewId: string | undefined
  kind: (typeof viewRegistry)[keyof typeof viewRegistry] | undefined
  /** What the kind needs; absent while there is no view to show. */
  ctx: ViewContext | undefined
}) {
  const { t } = useI18n()
  if (tableLoaded && routeViewId && !ctx) {
    return (
      <p role="status" className="p-6 text-sm text-[var(--db-text-muted)]">
        {t.viewUnavailable}
      </p>
    )
  }
  if (tablePending || recordsPending) return <Skeleton />
  if (tableError || recordsError) {
    return <LoadFailure baseId={baseId} tableError={tableError} recordsError={recordsError} />
  }
  return ctx && kind ? kind.render(ctx) : null
}
