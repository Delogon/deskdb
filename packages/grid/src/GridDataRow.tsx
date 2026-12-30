// biome-ignore-all lint/a11y/noRedundantRoles: the table elements are restyled with display block and absolute positioning for virtualisation, which drops their implicit table roles in some browsers, so the ARIA grid roles are explicit
// biome-ignore-all lint/a11y/noNoninteractiveElementToInteractiveRole: a table element carries the ARIA grid pattern (role grid and gridcell are allowed on table and td)
// biome-ignore-all lint/a11y/useFocusableInteractive: the grid cells are focusable through a roving tabindex that is set per cell, not as a literal
import type { VirtualItem } from '@tanstack/react-virtual'
import { GridCell } from './GridCell.tsx'
import type { GridBodyEnv } from './gridBodyEnv.ts'
import { colorWash, GUTTER_WIDTH } from './gridMetrics.ts'
import type { GridRow } from './types.ts'

interface GridDataRowProps {
  env: GridBodyEnv
  row: GridRow
  rowIndex: number
  vRow: VirtualItem
  isSelected: boolean
}

/** A record row: the number and selection gutter, then the virtual cells. */
export function GridDataRow({ env, row, rowIndex, vRow, isSelected }: GridDataRowProps) {
  const {
    columns,
    virtualColumns,
    editing,
    onSelectionChange,
    onExpandRecord,
    labels,
    toggleRowSelection,
    tabLeaves,
  } = env
  const isRowEditing = editing?.rowIndex === rowIndex
  return (
    <tr
      key={row.id}
      role="row"
      aria-rowindex={vRow.index + 2}
      aria-selected={isSelected || undefined}
      data-grid-row-color={row.rowColor}
      className={`group/row absolute left-0 flex w-full border-b border-[var(--db-border-subtle)] transition-colors ${
        isRowEditing ? 'z-20' : ''
      } ${
        isSelected
          ? 'bg-[var(--db-accent-soft)]'
          : 'bg-[var(--db-surface)] hover:bg-[var(--db-surface-hover)]'
      }`}
      style={{
        top: vRow.start,
        height: vRow.size,
        backgroundColor: isSelected ? undefined : colorWash(row.rowColor),
      }}
    >
      {/* Sticky row number / selection gutter */}
      <td
        role="gridcell"
        data-grid-row-index={rowIndex}
        aria-colindex={1}
        className={`sticky left-0 z-30 flex shrink-0 items-center justify-center border-r border-[var(--db-border)] p-0 text-xs tabular-nums text-[var(--db-text-muted)] ${
          isSelected
            ? 'bg-[var(--db-accent-soft)]'
            : 'bg-[var(--db-surface-subtle)] group-hover/row:bg-[var(--db-surface-hover)]'
        }`}
        style={{ width: GUTTER_WIDTH }}
      >
        {onSelectionChange ? (
          <label className="flex h-full min-w-0 flex-1 cursor-pointer items-center justify-center gap-1 px-0.5">
            <input
              type="checkbox"
              tabIndex={tabLeaves ? -1 : undefined}
              checked={isSelected}
              aria-label={`Select row ${rowIndex + 1}`}
              onKeyDown={(event) => {
                if (event.key === ' ' && isSelected && onExpandRecord) {
                  event.preventDefault()
                  onExpandRecord(row.id)
                }
              }}
              onChange={(e) => toggleRowSelection(rowIndex, (e.nativeEvent as MouseEvent).shiftKey)}
              className={`size-6 cursor-pointer rounded accent-[var(--db-accent)] focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] ${
                isSelected ? 'opacity-100' : 'opacity-45 group-hover/row:opacity-100'
              }`}
            />
            <span className="truncate text-right text-[11px] text-[var(--db-text-muted)]">
              {rowIndex + 1}
            </span>
          </label>
        ) : (
          <span>{rowIndex + 1}</span>
        )}
        {onExpandRecord ? (
          <button
            type="button"
            tabIndex={tabLeaves ? -1 : undefined}
            onClick={() => onExpandRecord(row.id)}
            aria-label={labels.expandRecord(rowIndex + 1)}
            title={labels.expandRecord(rowIndex + 1)}
            className="mr-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded text-sm opacity-0 group-hover/row:opacity-100 hover:bg-[var(--db-accent-soft)] hover:text-[var(--db-accent)] focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] pointer-coarse:opacity-100"
          >
            <span aria-hidden="true">↗</span>
          </button>
        ) : null}
      </td>

      {virtualColumns.map((vCol) =>
        columns[vCol.index] ? (
          <GridCell
            key={columns[vCol.index]?.id}
            env={env}
            row={row}
            rowIndex={rowIndex}
            vCol={vCol}
            isSelected={isSelected}
          />
        ) : null,
      )}
    </tr>
  )
}
