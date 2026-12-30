interface GridStatusFooterProps {
  rowCount: number
  totalCount?: number
  totalText?: string
  totalTitle?: string
  recordCountLabel?: string
  selectedCount: number
  loadingMore: boolean
  columnCount: number
  columnCountLabel?: (count: number) => string
}

/** The footer line: how many records are loaded, how many are selected, how many fields. */
export function GridStatusFooter({
  rowCount,
  totalCount,
  totalText,
  totalTitle,
  recordCountLabel,
  selectedCount,
  loadingMore,
  columnCount,
  columnCountLabel = (count) => `${count} ${count === 1 ? 'field' : 'fields'}`,
}: GridStatusFooterProps) {
  return (
    <div className="flex h-8 shrink-0 items-center justify-between border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 text-xs text-[var(--db-text-muted)]">
      <div className="flex items-center gap-3 tabular-nums">
        <span title={totalTitle}>
          {totalCount !== undefined
            ? `${rowCount.toLocaleString()} / ${totalText ?? totalCount.toLocaleString()}`
            : rowCount.toLocaleString()}
          {recordCountLabel ? ` ${recordCountLabel}` : ''}
        </span>
        {selectedCount > 0 ? (
          <span className="rounded-full bg-[var(--db-accent-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--db-accent)]">
            {selectedCount.toLocaleString()} selected
          </span>
        ) : null}
        {loadingMore ? <span>· …</span> : null}
      </div>
      <div className="hidden text-[11px] text-[var(--db-text-muted)] sm:block">
        {columnCountLabel(columnCount)}
      </div>
    </div>
  )
}
