import type { GridColumn, GridSummaryColumn } from '@deskdb/grid'
import { numberToText } from '../../lib/api/exact'
import type { ColumnSummary } from '../../lib/api/generated'
import { summaryOperatorsFor } from '../../lib/fieldTypes'
import { fill, type Messages } from '../../lib/i18n'

function summaryLabel(op: string, t: Messages): string {
  const labels: Record<string, string> = {
    count: t.gridSummaryCount,
    empty: t.gridSummaryEmpty,
    filled: t.gridSummaryFilled,
    unique: t.gridSummaryUnique,
    sum: t.gridSummarySum,
    average: t.gridSummaryAverage,
    min: t.gridSummaryMin,
    max: t.gridSummaryMax,
    earliest: t.gridSummaryEarliest,
    latest: t.gridSummaryLatest,
    checked: t.gridSummaryChecked,
  }
  return labels[op] ?? op
}

/**
 * The footer of each column: the operator chosen, the ones on offer, and the
 * value from the server. On a large table a value is an estimate, "at least",
 * or too slow to give.
 */
export function buildSummaryColumns(
  columns: readonly GridColumn[],
  chosen: readonly ColumnSummary[] | undefined,
  answer: Record<string, unknown> | undefined,
  t: Messages,
): Record<string, GridSummaryColumn> {
  const kinds = answer?._kinds as Record<string, string> | undefined
  return Object.fromEntries(
    columns.map((column) => {
      const value = answer?.[column.id]
      const kind = kinds?.[column.id]
      const spec: GridSummaryColumn = {
        operator: chosen?.find((item) => item.fieldId === column.id)?.operator,
        options: summaryOperatorsFor(column).map((op) => ({
          operator: op,
          label: summaryLabel(op, t),
        })),
        value:
          kind === 'tooSlow'
            ? '—'
            : typeof value === 'string' || typeof value === 'number'
              ? kind === 'estimate'
                ? fill(t.largeCountAbout, { count: numberToText(value) })
                : kind === 'capped'
                  ? `${numberToText(value)}+`
                  : numberToText(value)
              : undefined,
      }
      return [column.id, spec]
    }),
  )
}
