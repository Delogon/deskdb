// The card of a block with records: its title, what is to know about it, and
// the records below.
import type { ReactNode } from 'react'
import { Button } from '../../../components/ui'
import { useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'

export function BlockFrame({
  title,
  dropped,
  filterIncomplete = false,
  actions,
  fill = false,
  children,
}: {
  title?: string
  /** What the data left out; only people who may edit the page get it. */
  dropped?: unknown[]
  /** The filter lost a condition that the viewer may not see, or that is gone. */
  filterIncomplete?: boolean
  actions?: ReactNode
  /** The block keeps its height on the grid and its content scrolls inside. */
  fill?: boolean
  children: ReactNode
}) {
  const text = usePageText()
  return (
    <div
      className={`flex min-w-0 flex-col overflow-hidden rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] ${
        fill ? 'h-[var(--height)] min-h-0 md:h-auto md:flex-[1_1_var(--height)]' : ''
      }`}
    >
      {title || actions ? (
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] px-3 py-2">
          <h2 className="min-w-0 break-words text-sm font-semibold">{title}</h2>
          {actions}
        </div>
      ) : null}
      {dropped?.length ? (
        <p role="note" className="border-b border-[var(--db-border)] px-3 py-1.5 text-xs">
          {text.pageFieldsMissing}
        </p>
      ) : filterIncomplete ? (
        <p role="note" className="border-b border-[var(--db-border)] px-3 py-1.5 text-xs">
          {text.pageFilterIncomplete}
        </p>
      ) : null}
      {children}
    </div>
  )
}

export function Empty({ children }: { children: ReactNode }) {
  return (
    <p className="flex flex-1 items-center justify-center p-4 text-center text-sm text-[var(--db-text-muted)]">
      {children}
    </p>
  )
}

export function LoadMore({
  hasMore,
  loadingMore,
  loadMore,
}: {
  hasMore: boolean
  loadingMore: boolean
  loadMore: () => void
}) {
  const { t } = useI18n()
  if (!hasMore) return null
  return (
    <div className="flex justify-center p-2">
      <Button variant="quiet" disabled={loadingMore} onClick={loadMore}>
        {loadingMore ? t.loading : t.viewLoadMore}
      </Button>
    </div>
  )
}
