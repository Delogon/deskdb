import {
  formatClipboardCell,
  type GridColumn,
  type GridGroupHeader,
  type GridRow,
  type GridUser,
  getSelectOptions,
} from '@datenbank/grid'
import { numberToText } from './api/exact'
import type { RecordGroup } from './api/generated'

export interface GroupedRows {
  rows: GridRow[]
  headers: GridGroupHeader[]
  values: Map<string, Record<string, unknown> | null>
  keys: Set<string>
}

export function groupRows(
  rows: readonly GridRow[],
  levels: readonly GridColumn[],
  collapsed: ReadonlySet<string>,
  totals: readonly RecordGroup[],
  emptyLabel: string,
  users?: readonly GridUser[],
): GroupedRows {
  if (!levels.length) return { rows: [...rows], headers: [], values: new Map(), keys: new Set() }
  const byValues = new Map(totals.map((group) => [JSON.stringify(group.values), group]))
  const grouped: GroupedRows = { rows: [], headers: [], values: new Map(), keys: new Set() }

  const visit = (
    members: readonly GridRow[],
    level: number,
    path: unknown[],
    before: Record<string, unknown> | null,
    visible: boolean,
  ) => {
    const column = levels[level]
    if (!column) {
      if (visible) for (const row of members) grouped.rows.push(row)
      return
    }

    const groups = new Map<string, { value: unknown; members: GridRow[] }>()
    for (const row of members) {
      const value = row.values[column.id] ?? null
      const key = JSON.stringify(value)
      const group = groups.get(key)
      if (group) group.members.push(row)
      else groups.set(key, { value, members: [row] })
    }

    for (const { value, members: children } of groups.values()) {
      const nextPath = [...path, value]
      const pathKey = JSON.stringify(nextPath)
      const key = JSON.stringify([levels.slice(0, level + 1).map(({ id }) => id), nextPath])
      const total = byValues.get(pathKey)
      const isCollapsed = collapsed.has(key)
      const prefills =
        before && !column.readOnly && (!column.required || value != null)
          ? { ...before, [column.id]: value }
          : null
      grouped.keys.add(key)
      grouped.values.set(key, prefills)

      if (visible) {
        const valueLabel = formatClipboardCell(value, column, users) || emptyLabel
        grouped.headers.push({
          id: key,
          beforeRow: grouped.rows.length,
          level,
          field: column.name,
          value: valueLabel,
          count: total?.count ?? children.length,
          collapsed: isCollapsed,
          canAdd: prefills !== null,
          loadedCount: !total,
          color:
            column.type === 'singleSelect'
              ? getSelectOptions(column.options).find((option) => option.id === value)?.color
              : undefined,
          summaries: total?.summaries
            ? Object.fromEntries(
                Object.entries(total.summaries).flatMap(([id, summary]) =>
                  typeof summary === 'number' || typeof summary === 'string'
                    ? [[id, numberToText(summary)]]
                    : [],
                ),
              )
            : undefined,
        })
      }
      visit(children, level + 1, nextPath, prefills, visible && !isCollapsed)
    }
  }

  visit(rows, 0, [], {}, true)
  return grouped
}
