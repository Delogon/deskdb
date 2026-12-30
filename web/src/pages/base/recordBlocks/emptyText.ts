// What a block says when nothing matches: the page's variables by their
// values, such as "No Tasks with Status = Done".
import { type GridColumn, type GridUser, getSelectOptions } from '@deskdb/grid'
import { fill } from '../../../lib/i18n'
import type { PageMessages } from '../../../locales/pages'
import type { VariableValues } from '../blocks/types'

/** A filter as views and blocks write it. */
export interface FilterNode {
  operator: string
  fieldId?: string
  value?: unknown
  args?: FilterNode[]
}

/** The variable that a filter value names, as in {"var": "status"}. */
export function variableName(value: unknown): string | undefined {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return undefined
  const name = (value as { var?: unknown }).var
  return typeof name === 'string' && Object.keys(value).length === 1 ? name : undefined
}

const signs: Record<string, string> = {
  eq: '=',
  neq: '≠',
  gt: '>',
  gte: '≥',
  lt: '<',
  lte: '≤',
}

function valueText(
  value: unknown,
  column: GridColumn,
  users: readonly GridUser[] | undefined,
): string | undefined {
  const choices =
    column.type === 'collaborator' || column.type.endsWith('By')
      ? (users ?? [])
      : getSelectOptions(column.options)
  if (Array.isArray(value)) {
    return value.flatMap((item) => valueText(item, column, users) ?? []).join(', ') || undefined
  }
  if (value && typeof value === 'object') {
    const { from, to } = value as { from?: string; to?: string }
    return from || to ? `${from ?? ''} – ${to ?? ''}`.trim() : undefined
  }
  const choice = choices.find(({ id }) => id === value)
  if (choice) return choice.name
  // An id that names nothing here, such as a record, says nothing to a reader.
  if (typeof value === 'string' && /^[0-9a-f-]{36}$/i.test(value)) return undefined
  return value === undefined || value === null ? undefined : String(value)
}

export function emptyText(
  text: PageMessages,
  table: string,
  filter: FilterNode | undefined,
  variables: VariableValues,
  columns: readonly GridColumn[],
  users: readonly GridUser[] | undefined,
): string {
  if (!filter) return text.pageNoRecords
  const named: string[] = []
  const walk = (node: FilterNode) => {
    for (const child of node.args ?? []) walk(child)
    const name = variableName(node.value)
    const column = columns.find(({ id }) => id === node.fieldId)
    if (!name || !column) return
    const value = valueText(variables[name], column, users)
    if (value === undefined) return
    const sign = node.operator === 'contains' ? text.pageContains : (signs[node.operator] ?? '=')
    named.push(`${column.name} ${sign} ${value}`)
  }
  walk(filter)
  return named.length
    ? fill(text.pageNoMatchWith, { table, conditions: named.join(text.pageAnd) })
    : fill(text.pageNoMatch, { table })
}
