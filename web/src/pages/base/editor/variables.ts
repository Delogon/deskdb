// Variables of a page: which fits what, and names for new ones.
import type { Field } from '../../../lib/api/generated'
import type { PageBlock, PageVariable } from '../../../lib/api/pages'
import { valueTypeOf } from '../../../lib/fieldTypes'
import { variableName } from '../recordBlocks/emptyText'
import type { PropSchema } from './schema'

/** The variables that every page has. */
export const builtins: readonly PageVariable[] = [
  { name: 'me', type: 'person' },
  { name: 'today', type: 'date' },
  { name: 'now', type: 'date' },
]

export const isBuiltin = (name: string) => builtins.some((variable) => variable.name === name)

/** The variable types that a filter block has a control for. */
export const filterTypes: readonly PageVariable['type'][] = [
  'select',
  'person',
  'dateRange',
  'text',
  'checkbox',
  'record',
]

/** The table that a link or a reference field points at. */
export function targetTableOf(field: Pick<Field, 'type' | 'link' | 'options'>): string | undefined {
  const options = (field.options ?? {}) as { targetTableId?: string; tableId?: string }
  if (field.type === 'link') return field.link?.targetTableId ?? options.targetTableId
  return field.type === 'reference' ? options.tableId : undefined
}

const texts = ['text', 'longText', 'email', 'url', 'phone']
const people = ['collaborator', 'createdBy', 'lastModifiedBy']
const dates = ['date', 'dateTime', 'createdTime', 'lastModifiedTime']

/** Whether a filter can compare the field with the variable. */
export function comparable(variable: PageVariable, field: Field): boolean {
  const type = valueTypeOf(field) ?? ''
  switch (variable.type) {
    case 'text':
      return texts.includes(type)
    case 'number':
      return ['number', 'rating', 'autoNumber'].includes(type)
    case 'checkbox':
      return type === 'checkbox'
    case 'date':
    case 'dateRange':
      return dates.includes(type)
    case 'person':
      return people.includes(type)
    case 'select':
      return variable.fieldId === field.id
    case 'record':
      return variable.tableId !== undefined && targetTableOf(field) === variable.tableId
  }
}

/** Whether what the variable holds can be written to the field. */
export function writable(variable: PageVariable, field: Field): boolean {
  if (variable.name === 'today') return field.type === 'date'
  if (variable.name === 'now') return field.type === 'dateTime'
  switch (variable.type) {
    case 'text':
      return texts.includes(field.type)
    case 'number':
      return field.type === 'number' || field.type === 'rating'
    case 'checkbox':
    case 'date':
      return field.type === variable.type
    case 'dateRange':
      return false
    case 'person':
      return field.type === 'collaborator'
    case 'select':
      return variable.fieldId === field.id
    case 'record':
      return variable.tableId !== undefined && targetTableOf(field) === variable.tableId
  }
}

/** Whether two variables hold the same kind of value, so that one can set the other. */
export const sameKind = (a: PageVariable, b: PageVariable) =>
  a.type === b.type && a.tableId === b.tableId && a.fieldId === b.fieldId

export const namePattern = /^[A-Za-z][A-Za-z0-9_]{0,31}$/

/** A name for a new variable, made from what it is about, that is not taken. */
export function freeName(about: string, taken: readonly { name: string }[]): string {
  const words = about
    .replace(/[äöüßÄÖÜ]/g, (letter) => {
      const plain: Record<string, string> = { ä: 'ae', ö: 'oe', ü: 'ue', ß: 'ss' }
      return plain[letter.toLowerCase()] ?? ''
    })
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
  const joined = words
    .map((word, index) =>
      index === 0 ? word.toLowerCase() : word.charAt(0).toUpperCase() + word.slice(1).toLowerCase(),
    )
    .join('')
    .replace(/^[0-9]+/, '')
    .slice(0, 28)
  const base = joined || 'value'
  const used = new Set([...builtins, ...taken].map((variable) => variable.name))
  if (!used.has(base)) return base
  let number = 2
  while (used.has(`${base}${number}`)) number++
  return `${base}${number}`
}

type Schemas = ReadonlyMap<string, PropSchema>

/** Replaces what names a variable: `{"var": name}`, and what the schema says is a name. */
function renameIn(
  value: unknown,
  schema: PropSchema | undefined,
  from: string,
  to: string,
): unknown {
  if (Array.isArray(value)) return value.map((item) => renameIn(item, schema?.items, from, to))
  if (value && typeof value === 'object') {
    if (variableName(value) === from) return { var: to }
    return Object.fromEntries(
      Object.entries(value).map(([name, item]) => [
        name,
        renameIn(item, schema?.properties?.[name], from, to),
      ]),
    )
  }
  return schema?.['x-ref'] === 'variable' && value === from ? to : value
}

export const renameVariable = (
  blocks: readonly PageBlock[],
  schemas: Schemas,
  from: string,
  to: string,
) =>
  blocks.map((block) => ({
    ...block,
    props: renameIn(block.props, schemas.get(block.type), from, to) as PageBlock['props'],
  }))

/** The blocks that use a variable. */
export const usersOf = (blocks: readonly PageBlock[], schemas: Schemas, name: string) =>
  blocks.filter(
    (block) =>
      JSON.stringify(renameIn(block.props, schemas.get(block.type), name, '')) !==
      JSON.stringify(block.props),
  )
