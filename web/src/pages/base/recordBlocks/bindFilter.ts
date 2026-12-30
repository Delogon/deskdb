// The variables in a filter, for the views on a page that read their own data.
// As on the server, a condition whose variable is unset matches everything.
import type { VariableValues } from '../blocks/types'
import { type FilterNode, variableName } from './emptyText'

export function bindFilter(
  filter: FilterNode | undefined,
  variables: VariableValues,
): FilterNode | undefined {
  if (!filter) return undefined
  if (filter.args) {
    const args: FilterNode[] = []
    for (const arg of filter.args) {
      const bound = bindFilter(arg, variables)
      if (bound) args.push(bound)
      else if (filter.operator === 'or') return undefined
    }
    return args.length ? { operator: filter.operator, args } : undefined
  }
  const name = variableName(filter.value)
  if (name === undefined) return filter
  const value = variables[name]
  if (value === undefined || value === null) return undefined
  const { fieldId } = filter
  if (Array.isArray(value)) {
    // Several chosen options: any of them, or none of them.
    const negative = filter.operator === 'neq' || filter.operator === 'notContains'
    return {
      operator: negative ? 'and' : 'or',
      args: value.map((item) => ({ ...filter, value: item })),
    }
  }
  if (typeof value === 'object') {
    const { from, to } = value as { from?: string; to?: string }
    const args = [
      ...(from ? [{ operator: 'gte', fieldId, value: from }] : []),
      ...(to ? [{ operator: 'lte', fieldId, value: to }] : []),
    ]
    return { operator: 'and', args }
  }
  return { ...filter, value }
}
