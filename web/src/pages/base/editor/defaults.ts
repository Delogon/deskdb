// What a new block starts with, so that it shows something right away. Texts
// come from the table and the catalogue, and ids from the chosen table; a kind
// of block that is not named here is filled from its schema.
import type { Field, Table } from '../../../lib/api/generated'
import type { PageVariable } from '../../../lib/api/pages'
import { fill } from '../../../lib/i18n'
import type { PageMessages } from '../../../locales/pages'
import {
  fieldRules,
  isColumnField,
  isDateField,
  isGroupField,
  isImageField,
  isWeight,
  isWritable,
} from './hints'
import { kindOf, type PropSchema, type Props } from './schema'
import { targetTableOf } from './variables'

/** The width and height that a kind of block starts with. */
const sizes: Record<string, [number, number]> = {
  heading: [12, 1],
  text: [12, 2],
  divider: [12, 1],
  links: [6, 3],
  filter: [6, 1],
  button: [3, 1],
  metric: [3, 2],
  chart: [6, 6],
  list: [12, 6],
  board: [12, 8],
  gallery: [12, 7],
  record: [12, 7],
  view: [12, 8],
  form: [6, 7],
  totals: [12, 8],
}

export const sizeOf = (type: string): [number, number] => sizes[type] ?? [6, 4]

/** Whether the block is about a table that has to be chosen first. */
export function needsTable(type: string, schema: PropSchema): boolean {
  return (
    Boolean(schema.required?.includes('tableId')) ||
    (type === 'button' && 'tableId' in propsOf(schema))
  )
}

const propsOf = (schema: PropSchema) => schema.properties ?? {}

/** Whether the block shows the record that a variable holds. */
export const needsRecord = (schema: PropSchema): boolean =>
  Boolean(schema.required?.includes('record')) &&
  propsOf(schema).record?.['x-ref'] === 'variable' &&
  'tableId' in propsOf(schema)

export interface Start {
  type: string
  schema: PropSchema
  table?: Table
  /** The other tables of the base, for blocks that follow links. */
  tables: readonly Table[]
  /** The variable that the block uses or sets. */
  variable?: PageVariable
  text: PageMessages
}

/** What the server fills in, which is seldom what a page is about. */
const isSystem = (field: Field) =>
  ['createdTime', 'lastModifiedTime', 'createdBy', 'lastModifiedBy', 'autoNumber'].includes(
    field.type,
  )

/** Fields that say something in a column: the primary field first, and no pictures. */
const columns = (table: Table | undefined, most: number) => {
  const fields = [...(table?.fields ?? [])].sort(
    (a, b) => Number(b.isPrimary) - Number(a.isPrimary),
  )
  const plain = fields.filter(
    (field) => !isSystem(field) && !['attachment', 'longText'].includes(field.type),
  )
  return (plain.length ? plain : fields).slice(0, most).map((field) => field.id)
}

/** The links of a table of lines, such as a bill of materials, that start at the table. */
function linesOf(table: Table | undefined, tables: readonly Table[]): Props {
  if (!table) return {}
  for (const wanted of [true, false]) {
    for (const lines of tables) {
      const fields = lines.fields ?? []
      const toRecord = fields.find(
        (field) => field.type === 'link' && targetTableOf(field) === table.id,
      )
      const weight = fields.find(isWeight)
      if (!toRecord || !weight || lines.id === table.id) continue
      for (const link of fields) {
        const target = link.type === 'link' && link.id !== toRecord.id && targetTableOf(link)
        const items = target ? tables.find((candidate) => candidate.id === target) : undefined
        const numbers = items?.fields?.some((field) => field.type === 'number')
        if (!items || (wanted && !numbers)) continue
        return {
          linesTableId: lines.id,
          recordLink: toRecord.id,
          weightField: weight.id,
          itemsLink: link.id,
          itemsTableId: items.id,
        }
      }
    }
  }
  return {}
}

/** The properties of a new block. What cannot be guessed is left out, and the form asks for it. */
export function startProps({ type, schema, table, tables, variable, text }: Start): Props {
  const fields = table?.fields ?? []
  const first = (fits: (field: Field) => boolean) => fields.find(fits)
  const tableId = table?.id
  const name = table?.name ?? ''
  const set = (props: Props): Props =>
    Object.fromEntries(Object.entries(props).filter(([, value]) => value !== undefined))
  switch (type) {
    case 'heading':
      return { text: text.editorNewHeading, level: 2 }
    case 'text':
      return { markdown: text.editorNewText }
    case 'divider':
      return {}
    case 'links':
      return { style: 'list', items: tables[0] ? [{ tableId: tables[0].id }] : [] }
    case 'filter':
      return set({ variable: variable?.name })
    case 'list':
      return set({ tableId, title: name, fieldIds: columns(table, 5) })
    case 'board': {
      const by = first((field) => field.type === 'singleSelect') ?? first(isColumnField)
      return set({
        tableId,
        title: name,
        groupFieldId: by?.id,
        // A card shows the primary field as its title.
        fieldIds: columns(table, 5)
          .slice(1)
          .filter((id) => id !== by?.id)
          .slice(0, 3),
      })
    }
    case 'gallery':
      return set({
        tableId,
        title: name,
        imageFieldId: first(isImageField)?.id,
        fieldIds: columns(table, 4).slice(1),
      })
    case 'record': {
      const ids = fields
        .filter((field) => field.type !== 'attachment' && !isSystem(field))
        .map((field) => field.id)
      return set({
        tableId,
        record: variable?.name,
        fieldIds: ids.slice(0, 12),
        imageFieldId: first(isImageField)?.id,
        columns: ids.length > 4 ? 2 : undefined,
      })
    }
    case 'view':
      return set({
        tableId,
        viewId: (table?.views ?? []).find((view) => !view.personal)?.id,
      })
    case 'form': {
      const asked = fields.filter(isWritable)
      const needed = asked.filter((field) => field.required && field.defaultValue == null)
      const some = asked.slice(0, 6)
      return set({
        tableId,
        title: name ? fill(text.editorNewForm, { table: name }) : undefined,
        fields: [...some, ...needed.filter((field) => !some.includes(field))].map((field) =>
          field.required || field.isPrimary
            ? { fieldId: field.id, required: true }
            : { fieldId: field.id },
        ),
      })
    }
    case 'metric':
      return set({ tableId, label: name || text.pageBlockMetric, aggregate: { fn: 'count' } })
    case 'chart': {
      const by =
        first((field) => isDateField(field) && !isSystem(field)) ??
        first((field) => field.type === 'singleSelect') ??
        first(isDateField) ??
        first(isGroupField)
      return set({
        tableId,
        title: by ? fill(text.editorNewChart, { table: name, field: by.name }) : name,
        groupBy: by?.id,
        values: [{ fn: 'count' }],
      })
    }
    case 'button':
      return set({
        tableId,
        label: name ? fill(text.editorNewButton, { table: name }) : text.pageBlockButton,
        action: { type: 'create_record' },
      })
    case 'totals':
      return set({
        tableId,
        record: variable?.name,
        ...linesOf(table, tables),
      })
    default:
      return generic(type, schema, { table, variable })
  }
}

/** Required properties of a kind of block that nothing above knows. */
function generic(
  type: string,
  schema: PropSchema,
  { table, variable }: Pick<Start, 'table' | 'variable'>,
): Props {
  const props: Props = {}
  for (const name of schema.required ?? []) {
    const prop = propsOf(schema)[name]
    if (!prop) continue
    const fits = fieldRules[`${type}.${name}`]
    const field = table?.fields?.find((candidate) => !fits || fits(candidate, {}))
    switch (kindOf(prop)) {
      case 'ref':
        if (prop['x-ref'] === 'table') props[name] = table?.id
        else if (prop['x-ref'] === 'field') props[name] = field?.id
        else if (prop['x-ref'] === 'variable') props[name] = variable?.name
        break
      case 'refs':
        props[name] = prop['x-ref'] === 'field' ? columns(table, 3) : []
        break
      case 'text':
        props[name] = table?.name ?? ''
        break
      case 'choice':
        props[name] = prop.default ?? prop.enum?.[0]
        break
      case 'flag':
        props[name] = false
        break
      case 'number':
        props[name] = prop.default ?? prop.minimum ?? 0
        break
      case 'list':
        props[name] = []
        break
      case 'object':
        props[name] = generic(`${type}.${name}`, prop, { table, variable })
        break
      default:
    }
  }
  return Object.fromEntries(Object.entries(props).filter(([, value]) => value !== undefined))
}
