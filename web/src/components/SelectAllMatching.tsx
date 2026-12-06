import { fill, useI18n } from '../lib/i18n'

interface SelectAllMatchingProps {
  /** How many records are loaded, and all of them are selected. */
  loaded: number
  /** The count of matching records as a person reads it ("about 2.1 million"). */
  totalText: string
  /** True when every matching record is selected, by the filter. */
  all: boolean
  onSelectAll: () => void
  onClear: () => void
}

/**
 * "Select all" on a large table selects by filter, not by loading ids (M7-D08):
 * when every loaded record is selected and more match, this offers to select
 * all of them. The bulk actions then run as a job over the filter.
 */
export function SelectAllMatching({
  loaded,
  totalText,
  all,
  onSelectAll,
  onClear,
}: SelectAllMatchingProps) {
  const { t } = useI18n()
  return (
    <div
      role="status"
      className="flex flex-wrap items-center justify-center gap-2 border-b border-[var(--db-border)] bg-[var(--db-accent-soft)] px-3 py-1.5 text-xs"
    >
      <span>
        {all
          ? fill(t.largeAllSelected, { total: totalText })
          : fill(t.largeSelectAllPage, { count: loaded.toLocaleString() })}
      </span>
      <button
        type="button"
        className="font-semibold text-[var(--db-accent)] underline focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
        onClick={all ? onClear : onSelectAll}
      >
        {all ? t.largeSelectOnlyLoaded : fill(t.largeSelectAllMatching, { total: totalText })}
      </button>
    </div>
  )
}
