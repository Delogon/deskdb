// biome-ignore-all lint/a11y/noRedundantRoles: the table elements are restyled with display block and absolute positioning for virtualisation, which drops their implicit table roles in some browsers, so the ARIA grid roles are explicit
// biome-ignore-all lint/a11y/noNoninteractiveElementToInteractiveRole: a table element carries the ARIA grid pattern (role grid and gridcell are allowed on table and td)
// biome-ignore-all lint/a11y/useFocusableInteractive: the grid cells are focusable through a roving tabindex that is set per cell, not as a literal
import type { VirtualItem } from '@tanstack/react-virtual'
import { GridDataRow } from './GridDataRow.tsx'
import { GridGroupRow } from './GridGroupRow.tsx'
import type { GridBodyEnv } from './gridBodyEnv.ts'
import { type GridLayout, GUTTER_WIDTH } from './gridMetrics.ts'
import type { GridProps, GridRow } from './types.ts'

interface GridBodyProps {
  env: GridBodyEnv
  rows: readonly GridRow[]
  layout: GridLayout | null
  itemCount: number
  totalHeight: number
  virtualRows: readonly VirtualItem[]
  selectedRowIds?: ReadonlySet<string>
  emptyMessage: string
  onAddRow?: () => void
  onPasteNewRows?: GridProps['onPasteNewRows']
  onToggleGroup?: GridProps['onToggleGroup']
  onAddToGroup?: GridProps['onAddToGroup']
}

/** The virtualised body: the empty state, group header rows and record rows. */
export function GridBody({
  env,
  rows,
  layout,
  itemCount,
  totalHeight,
  virtualRows,
  selectedRowIds,
  emptyMessage,
  onAddRow,
  onPasteNewRows,
  onToggleGroup,
  onAddToGroup,
}: GridBodyProps) {
  const { columns, virtualColumns, pinnedCount, labels } = env
  return (
    <tbody
      role="rowgroup"
      className="relative block"
      style={{ height: itemCount === 0 ? 'auto' : totalHeight }}
    >
      {itemCount === 0 ? (
        <tr role="row" className="block border-b border-[var(--db-border-subtle)]">
          <td
            role="gridcell"
            className="flex flex-col items-start gap-3 px-6 py-10 text-sm text-[var(--db-text-muted)]"
          >
            <p>{emptyMessage}</p>
            {onAddRow ? (
              <button
                type="button"
                data-grid-empty-add-row
                aria-description={onPasteNewRows ? labels.newRowPasteHint : undefined}
                onClick={onAddRow}
                className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3.5 py-2 text-xs font-medium text-[var(--db-accent-text)] shadow-xs transition hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                <span aria-hidden="true" className="text-sm leading-none">
                  +
                </span>
                {labels.addRow}
              </button>
            ) : null}
          </td>
        </tr>
      ) : (
        virtualRows.map((vRow) => {
          const item = layout?.items[vRow.index]
          if (item && 'group' in item) {
            return (
              <tr
                key={item.group.id}
                role="row"
                aria-rowindex={vRow.index + 2}
                data-grid-group
                className="absolute left-0 block w-full border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]"
                style={{ top: vRow.start, height: vRow.size }}
              >
                <GridGroupRow
                  group={item.group}
                  columns={columns}
                  virtualColumns={virtualColumns}
                  gutterWidth={GUTTER_WIDTH}
                  pinnedCount={pinnedCount}
                  labels={labels.group}
                  onToggle={onToggleGroup}
                  onAdd={onAddToGroup}
                />
              </tr>
            )
          }
          const rowIndex = item?.rowIndex ?? vRow.index
          const row = rows[rowIndex]
          if (!row) return null
          const isSelected = selectedRowIds?.has(row.id) ?? false
          return (
            <GridDataRow
              key={row.id}
              env={env}
              row={row}
              rowIndex={rowIndex}
              vRow={vRow}
              isSelected={isSelected}
            />
          )
        })
      )}
    </tbody>
  )
}
