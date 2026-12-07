import type { VirtualItem } from '@tanstack/react-virtual'
import { GUTTER_WIDTH } from './gridMetrics.ts'
import type { GridColumn, GridLabels, GridProps } from './types.ts'

interface GridSummaryBarProps {
  columns: readonly GridColumn[]
  virtualColumns: readonly VirtualItem[]
  pinnedCount: number
  labels: GridLabels
  summaryColumns: NonNullable<GridProps['summaryColumns']>
  onSummaryChange: NonNullable<GridProps['onSummaryChange']>
}

/** The summary row under the records, one operator picker and value per summarised column. */
export function GridSummaryBar({
  columns,
  virtualColumns,
  pinnedCount,
  labels,
  summaryColumns,
  onSummaryChange,
}: GridSummaryBarProps) {
  return (
    <section
      aria-label={labels.summary.title}
      className="relative h-9 shrink-0 overflow-hidden border-t border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
    >
      <span
        className="absolute inset-y-0 left-0 z-30 flex items-center justify-center bg-[var(--db-surface-subtle)] text-xs font-semibold text-[var(--db-text-muted)]"
        style={{ width: GUTTER_WIDTH }}
        title={labels.summary.title}
        aria-hidden="true"
      >
        Σ
      </span>
      {virtualColumns.map((vCol) => {
        const col = columns[vCol.index]
        const spec = col && summaryColumns[col.id]
        if (!col || !spec) return null
        const pinned = vCol.index < pinnedCount
        const offset = GUTTER_WIDTH + vCol.start
        return (
          <div
            key={col.id}
            data-grid-summary={col.id}
            className={`absolute inset-y-0 flex items-center justify-between gap-1 border-r border-[var(--db-border-subtle)] bg-[var(--db-surface-subtle)] px-1.5 text-xs ${pinned ? 'z-20' : ''}`}
            style={{
              left: pinned ? offset : `calc(${offset}px - var(--db-grid-offset-x, 0px))`,
              width: vCol.size,
            }}
          >
            <select
              aria-label={labels.summary.control(col.name)}
              className="min-w-0 max-w-[55%] rounded p-0.5 text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              value={spec.operator ?? ''}
              onChange={(event) => onSummaryChange(col.id, event.target.value)}
            >
              <option value="">—</option>
              {spec.options.map((item) => (
                <option key={item.operator} value={item.operator}>
                  {item.label}
                </option>
              ))}
            </select>
            <span
              className="min-w-0 truncate font-medium tabular-nums text-[var(--db-text)]"
              title={spec.value}
            >
              {spec.value}
            </span>
          </div>
        )
      })}
    </section>
  )
}
