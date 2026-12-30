// Reading the JSON Schema of a block's properties: which control a property
// gets, which table its ids belong to, and where a problem belongs.
import type { PageProblem } from '../../../lib/api/pages'

export interface PropSchema {
  type?: 'object' | 'array' | 'string' | 'integer' | 'number' | 'boolean'
  description?: string
  properties?: Record<string, PropSchema>
  items?: PropSchema
  required?: string[]
  enum?: string[]
  minimum?: number
  maximum?: number
  default?: unknown
  /** What an id names: table, field, view, automation, page or variable. */
  'x-ref'?: string
  /** The property with the table of a field, a filter or an order, or the field of a value. */
  'x-of'?: string
  $ref?: string
}

export type PropKind =
  | 'ref'
  | 'refs'
  | 'filter'
  | 'sort'
  | 'value'
  | 'choice'
  | 'text'
  | 'number'
  | 'flag'
  | 'object'
  | 'list'

export function kindOf(schema: PropSchema): PropKind {
  const properties = schema.properties ?? {}
  if (schema.type === 'array') {
    if (schema['x-ref']) return 'refs'
    const items = Object.keys(schema.items?.properties ?? {})
    return items.length === 2 && items.includes('fieldId') && items.includes('direction')
      ? 'sort'
      : 'list'
  }
  if (schema['x-ref']) return 'ref'
  if (schema.$ref?.endsWith('/Filter') || ('operator' in properties && 'args' in properties)) {
    return 'filter'
  }
  if (schema.enum) return 'choice'
  switch (schema.type) {
    case 'object':
      return 'object'
    case 'integer':
    case 'number':
      return 'number'
    case 'boolean':
      return 'flag'
    case 'string':
      return 'text'
    default:
      return 'value'
  }
}

export type Props = Record<string, unknown>

/** The ids and names around a property by the name that holds them, as `x-of` uses them. */
export type Scope = Readonly<Record<string, string>>

export function scopeOf(outer: Scope, props: Props): Scope {
  const own = Object.entries(props).filter(
    (entry): entry is [string, string] => typeof entry[1] === 'string',
  )
  return { ...outer, ...Object.fromEntries(own) }
}

/** A path as problems write it, such as props.fields[0].fieldId, without its places in lists. */
export const withoutPlaces = (path: string) => path.replace(/\[\d+\]/g, '')

/** The problems at a property. With `within`, those of its parts as well. */
export function problemsAt(problems: readonly PageProblem[], path: string, within: boolean) {
  return problems.filter((problem) => {
    const at = problem.path ?? ''
    return (
      at === path || (within && at.startsWith(path) && ['.', '['].includes(at.charAt(path.length)))
    )
  })
}

/** The properties with one of them set, or left out when the value is undefined. */
export function withProp(props: Props, name: string, value: unknown): Props {
  const next = { ...props }
  if (value === undefined) delete next[name]
  else next[name] = value
  return next
}

/**
 * A value without what belongs to the table that a property names: fields,
 * filters and orders. An entry of a list that needs one of them goes.
 */
export function withoutTable(value: unknown, schema: PropSchema, table: string): unknown {
  if (value === undefined || schema['x-of'] === table) return undefined
  if (Array.isArray(value)) {
    const items = schema.items
    if (!items) return value
    const left = value.flatMap((item) => {
      const next = withoutTable(item, items, table) as Props | undefined
      return !next || items.required?.some((name) => next[name] === undefined) ? [] : [next]
    })
    return left.length > 0 ? left : undefined
  }
  if (!value || typeof value !== 'object' || !schema.properties) return value
  return Object.fromEntries(
    Object.entries(value).flatMap(([name, item]) => {
      const prop = schema.properties?.[name]
      const next = prop ? withoutTable(item, prop, table) : item
      return next === undefined ? [] : [[name, next]]
    }),
  )
}

/** Whether a property is about the table that another one names. */
export function isAbout(schema: PropSchema, table: string): boolean {
  return (
    schema['x-of'] === table ||
    (schema.items !== undefined && isAbout(schema.items, table)) ||
    Object.values(schema.properties ?? {}).some((prop) => isAbout(prop, table))
  )
}
