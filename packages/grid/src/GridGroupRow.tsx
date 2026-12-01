import type { VirtualItem } from '@tanstack/react-virtual'
import type { GridColumn, GridGroupHeader, GridGroupLabels } from './types.ts'

interface GridGroupRowProps {
  group: GridGroupHeader
  columns: readonly GridColumn[]
  virtualColumns: readonly VirtualItem[]
  gutterWidth: number
  pinnedCount: number
  labels: GridGroupLabels
  onToggle?: (id: string) => void
  onAdd?: (id: string) => void
}

export function GridGroupRow({
  group,
  columns,
  virtualColumns,
  gutterWidth,
  pinnedCount,
  labels,
  onToggle,
  onAdd,
}: GridGroupRowProps) {
  return (
    <td colSpan={columns.length + 1} className="block h-full w-full">
      <div
        className="sticky left-0 z-30 flex h-8 w-fit max-w-[85vw] items-center gap-2 bg-[var(--db-surface-subtle)] pr-2 text-xs"
        style={{ paddingLeft: 12 + group.level * 18 }}
      >
        <button
          type="button"
          className="inline-flex min-w-0 items-center gap-1.5 rounded px-1 py-1 text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
          aria-expanded={!group.collapsed}
          aria-label={labels.toggle(group.field, group.value, group.collapsed)}
          onClick={() => onToggle?.(group.id)}
        >
          <span aria-hidden="true" className="w-3 shrink-0 text-[var(--db-text-muted)]">
            {group.collapsed ? '▸' : '▾'}
          </span>
          <span className="shrink-0 text-[var(--db-text-muted)]">{group.field}</span>
          <span className="inline-flex min-w-0 items-center gap-1 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 font-medium">
            {group.color ? (
              <span
                aria-hidden="true"
                className="h-2 w-2 shrink-0 rounded-full"
                style={{ backgroundColor: group.color }}
              />
            ) : null}
            <span className="truncate">{group.value}</span>
          </span>
        </button>
        <span className="sr-only">{labels.count(group.count, group.loadedCount)}</span>
        <span aria-hidden="true" className="shrink-0 text-[var(--db-text-muted)] tabular-nums">
          {group.count}
        </span>
        {group.canAdd && onAdd ? (
          <button
            type="button"
            aria-label={labels.add(group.field, group.value)}
            className="rounded px-1.5 py-0.5 text-sm font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            onClick={() => onAdd(group.id)}
          >
            <span aria-hidden="true">+</span>
          </button>
        ) : null}
      </div>
      {group.summaries ? (
        <div className="relative flex h-5 text-right text-[11px] text-[var(--db-text-muted)] tabular-nums">
          <div
            className="sticky left-0 z-20 shrink-0 bg-[var(--db-surface-subtle)]"
            style={{ width: gutterWidth }}
          />
          {virtualColumns.map((vCol) => {
            const field = columns[vCol.index]
            if (!field) return null
            const value = group.summaries?.[field.id]
            const pinned = vCol.index < pinnedCount
            return (
              <span
                key={field.id}
                data-grid-group-summary={field.id}
                className={`h-full truncate px-2 ${pinned ? 'sticky z-10 shrink-0 bg-[var(--db-surface-subtle)]' : 'absolute top-0'}`}
                title={value}
                style={{ left: gutterWidth + vCol.start, width: vCol.size }}
              >
                {value}
              </span>
            )
          })}
        </div>
      ) : null}
    </td>
  )
}
