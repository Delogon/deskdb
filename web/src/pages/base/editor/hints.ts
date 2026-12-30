// What the JSON Schema of a block cannot say: which fields a picker offers,
// which properties belong together, and the order of the form. The form works
// without any of this, so a new kind of block needs nothing here; the server
// checks the rest.
//
// A path is `<block type>.<property path>` without places in lists, such as
// `button.action.values.fieldId`.
import type { Field } from '../../../lib/api/generated'
import type { PageVariable } from '../../../lib/api/pages'
import { isDerived, valueTypeOf } from '../../../lib/fieldTypes'
import type { Props, Scope } from './schema'
import { filterTypes, targetTableOf } from './variables'

const oneOf =
  (...types: string[]) =>
  (field: Field) =>
    types.includes(field.type)

const isFormula = (field: Field, ...results: string[]) =>
  field.type === 'formula' && !isDerived(field) && results.includes(valueTypeOf(field) ?? '')

export const isNumberField = (field: Field) =>
  oneOf('number', 'rating', 'autoNumber')(field) || isFormula(field, 'number')
export const isDateField = (field: Field) =>
  oneOf('date', 'dateTime', 'createdTime', 'lastModifiedTime')(field) ||
  isFormula(field, 'date', 'dateTime')
export const isGroupField = oneOf('singleSelect', 'checkbox', 'text')
export const isColumnField = oneOf('singleSelect', 'collaborator')
export const isImageField = oneOf('attachment')
/** Fields that a form asks for and a button sets. */
export const isWritable = (field: Field) => !field.readOnly && field.type !== 'attachment'
export const isWeight = (field: Field) =>
  field.type === 'number' || (field.type === 'formula' && valueTypeOf(field) === 'number')
const linkTo = (table: string) => (field: Field, scope: Scope) =>
  field.type === 'link' && (!scope[table] || targetTableOf(field) === scope[table])

const isPlainNumber = oneOf('number')

/** Which fields fit a property. Without an entry, all of the table do. */
export const fieldRules: Record<string, (field: Field, scope: Scope) => boolean> = {
  'board.groupFieldId': isColumnField,
  'board.coverFieldId': isImageField,
  'gallery.imageFieldId': isImageField,
  'record.imageFieldId': isImageField,
  'button.action.values.fieldId': isWritable,
  'form.fields.fieldId': isWritable,
  'chart.groupBy': (field) => isDateField(field) || isGroupField(field),
  'chart.splitBy': (field, scope) => isGroupField(field) && field.id !== scope.groupBy,
  'chart.values.fieldId': isNumberField,
  'metric.aggregate.fieldId': isNumberField,
  'metric.compare.dateFieldId': isDateField,
  'totals.linesLink': linkTo('linesTableId'),
  'totals.recordLink': linkTo('tableId'),
  'totals.itemsLink': linkTo('itemsTableId'),
  'totals.weightField': isWeight,
  'totals.divideByField': isWeight,
  'totals.fieldIds': isPlainNumber,
  'totals.groups.fieldIds': isPlainNumber,
  'totals.fields.fieldId': isPlainNumber,
}

/** The names of properties that take a record variable of the block's table. */
const recordProps = new Set(['record', 'select'])

/** Which variables fit a property that names one. */
export function variableFits(path: string, variable: PageVariable, scope: Scope): boolean {
  if (path === 'filter.variable') return filterTypes.includes(variable.type)
  if (path === 'form.variable' || recordProps.has(path.split('.').at(-1) ?? '')) {
    return variable.type === 'record' && variable.tableId === scope.tableId
  }
  return true
}

/** Whether a property that names a variable is about a record of the block's table. */
export const wantsRecord = (path: string) =>
  path === 'form.variable' || recordProps.has(path.split('.').at(-1) ?? '')

export interface Around {
  /** The properties of the block. */
  root: Props
  /** The object that holds the property. */
  owner: Props
  /** A field of any table that the block names. */
  field: (id: unknown) => Field | undefined
}

const action = ({ root }: Around) => (root.action as Props | undefined)?.type
const writes = (around: Around) =>
  action(around) === 'create_record' || action(around) === 'update_record'
const opensRecord = (around: Around) =>
  action(around) === 'open' && Boolean((around.root.action as Props).openRecord)
const onDates = ({ root, field }: Around) => {
  const by = field(root.groupBy)
  return !by || isDateField(by)
}

/** When a property has a meaning. While it has none it is not shown, and taken out. */
export const visibleWhen: Record<string, (around: Around) => boolean> = {
  'button.tableId': (a) => writes(a) || opensRecord(a) || action(a) === 'run_automation',
  'button.record': (a) =>
    Boolean(a.root.tableId) &&
    (action(a) === 'update_record' || opensRecord(a) || action(a) === 'run_automation'),
  'button.action.values': writes,
  'button.action.pageId': (a) => action(a) === 'open',
  'button.action.viewId': (a) => action(a) === 'open',
  'button.action.openRecord': (a) => action(a) === 'open',
  'button.action.variable': (a) => action(a) === 'set_variable',
  'button.action.value': (a) => action(a) === 'set_variable' && Boolean(a.owner.variable),
  'button.action.automationId': (a) => action(a) === 'run_automation',
  'chart.bucket': onDates,
  'chart.range': onDates,
  'chart.splitBy': ({ root }) => root.type !== 'pie',
  'chart.values.fieldId': ({ owner }) => owner.fn !== 'count',
  'metric.aggregate.fieldId': ({ owner }) => owner.fn !== 'count',
  'metric.currency': ({ root }) => root.format === 'currency',
  'form.message': ({ root }) => (root.after ?? 'message') === 'message',
  'form.variable': ({ root }) => root.after === 'set_variable',
  'totals.unitLabel': ({ root }) => Boolean(root.divideByField),
}

/** Properties of which exactly one is set: the form asks which, and shows that one. */
export const alternatives: Record<string, readonly string[]> = {
  'button.action': ['pageId', 'viewId', 'openRecord'],
  'links.items': ['pageId', 'tableId', 'viewId', 'url'],
  totals: ['recordLink', 'linesLink'],
}

/** Texts of more than one line. */
export const longTexts = new Set(['markdown', 'message', 'confirm', 'help'])

/** The order in a form; what is not named follows, required properties first. */
const order = [
  'text',
  'level',
  'markdown',
  'title',
  'label',
  'style',
  'action',
  'type',
  'tableId',
  'viewId',
  'groupFieldId',
  'groupBy',
  'values',
  'aggregate',
  'splitBy',
  'bucket',
  'range',
  'fn',
  'record',
  'linesTableId',
  'recordLink',
  'linesLink',
  'weightField',
  'itemsLink',
  'itemsTableId',
  'fieldId',
  'variable',
  'value',
  'default',
  'required',
  'items',
  'name',
  'titleFieldId',
  'imageFieldId',
  'coverFieldId',
  'fieldIds',
  'fields',
  'groups',
  'divideByField',
  'unitLabel',
  'unit',
  'reference',
  'format',
  'currency',
  'filter',
  'sort',
  'period',
  'dateFieldId',
  'compare',
  'select',
  'editable',
  'layout',
  'columns',
  'fit',
  'hideEmpty',
  'hide',
  'per',
  'pageSize',
  'submitLabel',
  'after',
  'message',
  'confirm',
  'help',
]

export function inOrder(names: readonly string[], required: readonly string[]): string[] {
  const rank = (name: string) => {
    const at = order.indexOf(name)
    return at >= 0 ? at : order.length + (required.includes(name) ? 0 : 1)
  }
  return [...names].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
}

/** The properties without those that have no meaning beside the others. */
export function tidy(type: string, root: Props, field: Around['field']): Props {
  const walk = (value: unknown, path: string): unknown => {
    if (Array.isArray(value)) return value.map((item) => walk(item, path))
    if (!value || typeof value !== 'object') return value
    const owner = value as Props
    return Object.fromEntries(
      Object.entries(owner).flatMap(([name, item]) => {
        const at = `${path}.${name}`
        const visible = visibleWhen[at]
        return visible && !visible({ root, owner, field }) ? [] : [[name, walk(item, at)]]
      }),
    )
  }
  return walk(root, type) as Props
}
