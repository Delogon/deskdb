import type { GridColumn } from '@deskdb/grid'
import type { Field } from './api/generated'

/**
 * What a field type can do, in one place. The server answers many of these
 * questions per field (filter operators, sortable, readOnly); what it does not
 * answer, and the pages used to decide each for themselves, lives here.
 */

/** The part of a field these helpers read. */
export interface TypedField {
  type: string
  options?: unknown
}

/**
 * The options of a field as the grid reads them. The API describes `options`
 * as `unknown`; this is the one place it is narrowed to a record.
 */
export function fieldOptions(field: { options?: unknown }): Record<string, unknown> | undefined {
  return (field.options ?? undefined) as Record<string, unknown> | undefined
}

/** A field as the grid sees it, with the page's own additions. */
export function toGridColumn(
  field: Pick<Field, 'id' | 'name' | 'type' | 'options'> &
    Partial<Pick<Field, 'description' | 'readOnly' | 'isPrimary' | 'required' | 'unique'>> & {
      defaultValue?: unknown
      link?: Field['link'] | null
    },
  extras: Partial<GridColumn> = {},
): GridColumn {
  return {
    id: field.id,
    name: field.name,
    type: field.type,
    description: field.description,
    readOnly: field.readOnly,
    isPrimary: field.isPrimary,
    required: field.required,
    unique: field.unique,
    defaultValue: field.defaultValue,
    options: fieldOptions(field),
    link: field.link ?? undefined,
    ...extras,
  }
}

const FORMULA_RESULT_TYPES: Readonly<Record<string, string>> = {
  number: 'number',
  boolean: 'checkbox',
  date: 'date',
  'date and time': 'dateTime',
  text: 'text',
}

/**
 * The type a field's values have. A formula takes the type of its result; any
 * other field is its own type. A formula without a known result has none.
 */
export function valueTypeOf(field: TypedField | undefined): string | undefined {
  if (field?.type !== 'formula') return field?.type
  const result = fieldOptions(field)?.resultType
  return typeof result === 'string' ? FORMULA_RESULT_TYPES[result] : undefined
}

/**
 * A value that comes from linked records: a lookup, a rollup, or a formula
 * that reads one. The server can show it but not sort, filter, group or
 * summarise by it.
 */
export const isDerived = (field: TypedField): boolean =>
  field.type === 'lookup' ||
  field.type === 'rollup' ||
  (field.type === 'formula' && fieldOptions(field)?.derived === true)

const NUMERIC = ['number', 'rating', 'autoNumber']
const TEMPORAL = ['date', 'dateTime', 'createdTime', 'lastModifiedTime']

/** Holds numbers the server can add up. */
export const isNumeric = (field: TypedField): boolean =>
  !isDerived(field) && NUMERIC.includes(valueTypeOf(field) ?? '')

/** A date or a time the server can group by. */
export const isTemporal = (field: TypedField): boolean =>
  !isDerived(field) && TEMPORAL.includes(valueTypeOf(field) ?? '')

/** Holds days only, with no time of day. */
export const isDayOnly = (field: TypedField): boolean => valueTypeOf(field) === 'date'

/** A field whose own values can be placed on a calendar. */
export const isCalendarField = (field: { type: string }): boolean =>
  field.type === 'date' || field.type === 'dateTime'

/** A field that can stack a kanban board. */
export const canStackKanban = (field: { type: string }): boolean =>
  field.type === 'singleSelect' || field.type === 'collaborator'

/** A field that rows can be coloured by. */
export const canColourBy = (field: { type: string }): boolean =>
  field.type === 'singleSelect' || field.type === 'multiSelect'

/** A field a chart can split its series by. */
export const canSplitBy = (field: { type: string }): boolean =>
  ['singleSelect', 'collaborator', 'text'].includes(field.type)

/** A field whose group totals the grid asks the server for. */
export const hasGroupTotal = (field: TypedField): boolean =>
  !isDerived(field) && ['number', 'checkbox'].includes(valueTypeOf(field) ?? '')

/** Types whose values the server computes, so a person cannot type them. */
const COMPUTED_TYPES = new Set([
  'autoNumber',
  'formula',
  'createdTime',
  'lastModifiedTime',
  'createdBy',
  'lastModifiedBy',
  'attachment',
  'lookup',
  'rollup',
])
export const isComputedType = (type: string): boolean => COMPUTED_TYPES.has(type)

/** The summary operators a column footer offers for the field. */
export function summaryOperatorsFor(field: TypedField): string[] {
  if (isDerived(field)) return ['count']
  const type = valueTypeOf(field)
  const count = ['count', 'empty', 'filled', 'unique']
  if (NUMERIC.includes(type ?? '')) return [...count, 'sum', 'average', 'min', 'max']
  if (TEMPORAL.includes(type ?? '')) return [...count, 'earliest', 'latest']
  return type === 'checkbox' ? [...count, 'checked'] : count
}
