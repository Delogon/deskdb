// The properties of a block as a form, made from their JSON Schema. A kind of
// block needs no form of its own; hints.ts says what the schema cannot.
import type { GridUser } from '@deskdb/grid'
import { ChevronRight, Plus, TriangleAlert } from 'lucide-react'
import { type ReactElement, useState } from 'react'
import { GridFilters, variableMark } from '../../../components/GridFilters'
import { Button, inputCompact, Select, TextInput } from '../../../components/ui'
import type { Field, Filter } from '../../../lib/api/generated'
import { fill } from '../../../lib/i18n'
import { type PageMessages, usePageText } from '../../../locales/pages'
import { useBlockKit, useEditorKit } from './context'
import {
  alternatives,
  fieldRules,
  inOrder,
  longTexts,
  variableFits,
  visibleWhen,
  wantsRecord,
} from './hints'
import {
  AutomationPicker,
  FieldPicker,
  FieldsPicker,
  ListButtons,
  moved,
  PagePicker,
  TablePicker,
  VariablePicker,
  ViewPicker,
} from './pickers'
import { Check, Group, Problems, Row } from './Row'
import {
  kindOf,
  type PropSchema,
  type Props,
  problemsAt,
  type Scope,
  scopeOf,
  withProp,
} from './schema'
import { FieldValue, SetValue, variableLabel } from './values'
import { builtins, comparable, filterTypes } from './variables'

const words = (name: string) => {
  const spaced = name
    .replace(/Ids?$/, '')
    .replace(/([A-Z])/g, (letter) => ` ${letter.toLowerCase()}`)
  return spaced.charAt(0).toUpperCase() + spaced.slice(1)
}

const lookUp = (texts: Record<string, string>, hint: string): string | undefined =>
  texts[hint] ?? texts[hint.split('.').at(-1) ?? '']

/** What a property is called: its own words, those of its name, or its name in words. */
export const labelOf = (text: PageMessages, hint: string): string =>
  lookUp(text.editorProps, hint) ?? words(hint.split('.').at(-1) ?? '')

const helpOf = (text: PageMessages, hint: string, schema: PropSchema): string | undefined =>
  (text.editorHelp as Record<string, string>)[hint] ??
  // The schema explains what the catalogue has no words for.
  (lookUp(text.editorProps, hint) === undefined ? schema.description : undefined)

const optionOf = (text: PageMessages, value: string): string =>
  (text.editorOptions as Record<string, string>)[value] ?? words(value)

interface PropProps {
  /** Where the property is in the block, as problems name it: props.fields[0].label. */
  path: string
  /** The same without places in lists, after the kind of block: form.fields.label. */
  hint: string
  schema: PropSchema
  required: boolean
  value: unknown
  owner: Props
  scope: Scope
  onChange: (value: unknown, key: string) => void
}

/** The properties of an object, each with its control. */
export function ObjectFields({
  path,
  hint,
  schema,
  value,
  root,
  scope: outer,
  onChange,
}: {
  path: string
  hint: string
  schema: PropSchema
  value: Props
  /** The properties of the whole block. */
  root: Props
  scope: Scope
  /** `key` names the property that was changed, for undo. */
  onChange: (value: Props, key: string) => void
}) {
  const { field } = useBlockKit()
  const scope = scopeOf(outer, value)
  const properties = schema.properties ?? {}
  const required = schema.required ?? []
  const either = alternatives[hint]
  const shown = inOrder(Object.keys(properties), required).filter(
    (name) => visibleWhen[`${hint}.${name}`]?.({ root, owner: value, field }) ?? true,
  )
  const change = (name: string, next: unknown, key: string) => {
    const changed = withProp(value, name, next)
    // A value belongs to its field.
    if (properties[name]?.['x-ref'] === 'field' || properties[name]?.['x-ref'] === 'variable') {
      for (const [other, prop] of Object.entries(properties)) {
        if (prop['x-of'] === name || (name === 'variable' && other === 'value')) {
          delete changed[other]
        }
      }
    }
    onChange(changed, key)
  }
  const prop = (name: string) => {
    const own = properties[name]
    if (!own) return null
    return (
      <Property
        key={name}
        path={`${path}.${name}`}
        hint={`${hint}.${name}`}
        schema={own}
        required={required.includes(name)}
        value={value[name]}
        owner={value}
        root={root}
        scope={scope}
        onChange={(next, key) => change(name, next, key)}
      />
    )
  }
  const group = either?.filter((name) => shown.includes(name)) ?? []
  return (
    <>
      {shown.map((name) => {
        if (!group.includes(name)) return prop(name)
        return name === group[0] ? (
          <OneOf
            key="either"
            hint={hint}
            names={group}
            value={value}
            onChoose={(chosen) => {
              const next = { ...value }
              for (const other of group) if (other !== chosen) delete next[other]
              if (chosen === 'openRecord') next.openRecord = true
              onChange(next, `${path}:either`)
            }}
          >
            {(chosen) => (chosen === 'openRecord' ? null : prop(chosen))}
          </OneOf>
        ) : null
      })}
    </>
  )
}

/** Asks which of several properties is set, and shows that one. */
function OneOf({
  hint,
  names,
  value,
  onChoose,
  children,
}: {
  hint: string
  names: readonly string[]
  value: Props
  onChoose: (name: string) => void
  children: (name: string) => ReactElement | null
}) {
  const text = usePageText()
  const set = names.find((name) => value[name] !== undefined)
  const [picked, setPicked] = useState<string>()
  const chosen = set ?? picked ?? names[0] ?? ''
  return (
    <>
      <Row label={lookUp(text.editorEither, hint) ?? text.editorKind}>
        <Select
          value={chosen}
          onChange={(event) => {
            setPicked(event.target.value)
            onChoose(event.target.value)
          }}
        >
          {names.map((name) => (
            <option key={name} value={name}>
              {labelOf(text, `${hint}.${name}`)}
            </option>
          ))}
        </Select>
      </Row>
      {children(chosen)}
    </>
  )
}

/** One property with the control that its schema asks for. */
function Property({ root, ...props }: PropProps & { root: Props }): ReactElement | null {
  const { path, hint, schema, required, value, owner, scope, onChange } = props
  const text = usePageText()
  const { tables, problems: all } = useBlockKit()
  const label = labelOf(text, hint)
  const help = helpOf(text, hint, schema)
  const kind = kindOf(schema)
  const set = (next: unknown) => onChange(next, path)
  const problems = problemsAt(all, path, kind !== 'object' && kind !== 'list')
  const row = { label, help, problems }
  const string = typeof value === 'string' ? value : undefined
  const table = tables.get(scope[schema['x-of'] ?? 'tableId'] ?? '')
  const rule = fieldRules[hint]
  const fitting = table?.fields?.filter((field) => !rule || rule(field, scope))

  switch (kind) {
    case 'ref': {
      const picker = { value: string, required, onChange: set }
      switch (schema['x-ref']) {
        case 'table':
          return (
            <Row {...row}>
              <TablePicker {...picker} />
            </Row>
          )
        case 'view':
          return (
            <Row {...row}>
              <ViewPicker {...picker} tableId={scope.tableId} />
            </Row>
          )
        case 'page':
          return (
            <Row {...row}>
              <PagePicker {...picker} />
            </Row>
          )
        case 'automation':
          return (
            <Row {...row}>
              <AutomationPicker {...picker} />
            </Row>
          )
        case 'variable':
          return (
            <Row {...row}>
              <VariablePicker
                {...picker}
                path={hint}
                scope={scope}
                fits={(variable) => variableFits(hint, variable, scope)}
                types={wantsRecord(hint) ? ['record'] : filterTypes}
              />
            </Row>
          )
        default:
          return (
            <Row {...row}>
              <FieldPicker {...picker} fields={fitting} />
            </Row>
          )
      }
    }
    case 'refs':
      return (
        <Group {...row}>
          <FieldsPicker
            label={label}
            value={Array.isArray(value) ? value : []}
            fields={fitting ?? []}
            onChange={(ids) => set(ids.length || required ? ids : undefined)}
          />
        </Group>
      )
    case 'filter':
      return (
        <Group {...row}>
          <FilterInput
            key={table?.id}
            fields={table?.fields ?? []}
            value={value as Filter | undefined}
            onChange={set}
          />
        </Group>
      )
    case 'sort':
      return (
        <Group {...row}>
          <SortInput
            label={label}
            fields={(table?.fields ?? []).filter((field) => field.sortable)}
            value={Array.isArray(value) ? value : []}
            onChange={(sort) => set(sort.length ? sort : undefined)}
          />
        </Group>
      )
    case 'value':
      return <ValueProperty hint={hint} owner={owner} value={value} {...row} onChange={set} />
    case 'choice': {
      const fallback = typeof schema.default === 'string' ? schema.default : undefined
      return (
        <Row {...row}>
          <Select
            value={string ?? fallback ?? ''}
            onChange={(event) => {
              const next = event.target.value
              set(!required && (next === '' || next === fallback) ? undefined : next)
            }}
          >
            {required || fallback !== undefined ? null : (
              <option value="">{text.editorAutomatic}</option>
            )}
            {(schema.enum ?? []).map((option) => (
              <option key={option} value={option}>
                {optionOf(text, option)}
              </option>
            ))}
          </Select>
        </Row>
      )
    }
    case 'flag':
      return <Check {...row} checked={value === true} onChange={(on) => set(on || undefined)} />
    case 'number':
      return (
        <Row {...row}>
          <TextInput
            type="number"
            min={schema.minimum}
            max={schema.maximum}
            step={schema.type === 'integer' ? 1 : 'any'}
            placeholder={schema.default === undefined ? undefined : String(schema.default)}
            value={typeof value === 'number' ? String(value) : ''}
            onChange={(event) => {
              const next = event.target.valueAsNumber
              set(Number.isNaN(next) ? undefined : next)
            }}
          />
        </Row>
      )
    case 'object':
      return (
        <Folded
          label={label}
          help={help}
          problems={problems}
          // What a block needs is there to see; what it can do without is folded.
          open={required || value !== undefined}
          foldable={!required}
        >
          <ObjectFields
            path={path}
            hint={hint}
            schema={schema}
            value={(value ?? {}) as Props}
            root={root}
            scope={scope}
            onChange={(next, key) =>
              onChange(required || Object.keys(next).length > 0 ? next : undefined, key)
            }
          />
        </Folded>
      )
    case 'list':
      return <ListProperty {...props} root={root} label={label} help={help} problems={problems} />
    default: {
      const long = longTexts.has(hint.split('.').at(-1) ?? '')
      const write = (next: string) => set(next || (required ? '' : undefined))
      return (
        <Row {...row}>
          {long ? (
            <textarea
              rows={hint === 'text.markdown' ? 10 : 3}
              className={inputCompact}
              value={string ?? ''}
              onChange={(event) => write(event.target.value)}
            />
          ) : (
            <TextInput value={string ?? ''} onChange={(event) => write(event.target.value)} />
          )}
        </Row>
      )
    }
  }
}

/** A property without a type: the value of a field, or of a variable. */
function ValueProperty({
  hint,
  owner,
  value,
  label,
  help,
  problems,
  onChange,
}: Pick<PropProps, 'hint' | 'owner' | 'value'> & {
  label: string
  help?: string
  problems: ReturnType<typeof problemsAt>
  onChange: (value: unknown) => void
}) {
  const { variables } = useEditorKit()
  const { field: find } = useBlockKit()
  const field = find(owner.fieldId)
  const variable = variables.find((candidate) => candidate.name === owner.variable)
  if (!field && !variable) return null
  return (
    <Group label={label} help={help} problems={problems}>
      {field ? (
        <FieldValue
          field={field}
          label={label}
          value={value}
          linksFixed={hint.startsWith('button.')}
          onChange={onChange}
        />
      ) : variable ? (
        <SetValue variable={variable} label={label} value={value} onChange={onChange} />
      ) : null}
    </Group>
  )
}

/** A part of the form under a heading, folded while it is not used. */
function Folded({
  label,
  help,
  problems,
  open,
  foldable,
  children,
}: {
  label: string
  help?: string
  problems: ReturnType<typeof problemsAt>
  open: boolean
  foldable: boolean
  children: ReactElement
}) {
  const body = (
    <div className="space-y-4 border-l-2 border-[var(--db-border)] pl-3">
      {help ? <p className="text-xs text-[var(--db-text-muted)]">{help}</p> : null}
      {children}
      <Problems list={problems} />
    </div>
  )
  if (!foldable) return <Group label={label}>{body}</Group>
  return (
    <details open={open || undefined} className="group">
      <summary className="mb-2 flex cursor-pointer list-none items-center gap-1 text-sm font-medium">
        <ChevronRight
          size={14}
          aria-hidden="true"
          className="transition-transform group-open:rotate-90"
        />
        {label}
      </summary>
      {body}
    </details>
  )
}

/** The entries of a list, each with its own properties. */
function ListProperty({
  path,
  hint,
  schema,
  required,
  value,
  root,
  scope,
  label,
  help,
  problems,
  onChange,
}: PropProps & {
  root: Props
  label: string
  help?: string
  problems: ReturnType<typeof problemsAt>
}) {
  const text = usePageText()
  const { tables } = useEditorKit()
  const { tables: named, field: find, problems: all } = useBlockKit()
  const [opened, setOpened] = useState<number>()
  const items = schema.items ?? {}
  const list = (Array.isArray(value) ? value : []) as Props[]
  const fieldProp = items.properties?.fieldId
  const of = fieldProp?.['x-of']
  const rule = fieldRules[`${hint}.fieldId`]
  const fields = (of ? named.get(scope[of] ?? '')?.fields : undefined)?.filter(
    (field) => !rule || rule(field, scope),
  )
  // An entry that is about a field is made by choosing the field.
  const byField = Boolean(fieldProp && items.required?.includes('fieldId'))
  const free = (fields ?? []).filter((field) => !list.some((item) => item.fieldId === field.id))

  const write = (next: Props[], key = `${path}:list`) =>
    onChange(next.length || required ? next : undefined, key)
  const add = (item: Props) => {
    setOpened(list.length)
    write([...list, item])
  }
  const nameOf = (item: Props, index: number): string => {
    const field = find(item.fieldId)
    if (typeof item.fn === 'string') {
      return [optionOf(text, item.fn), field?.name].filter(Boolean).join(': ')
    }
    if (field) return typeof item.label === 'string' && item.label ? item.label : field.name
    const own = item.label ?? item.name ?? item.url
    if (typeof own === 'string' && own) return own
    const table = tables.find((candidate) => candidate.id === item.tableId)
    return table?.name ?? fill(text.editorItem, { number: index + 1 })
  }

  return (
    <Group label={label} help={help} problems={problems}>
      {list.map((item, index) => {
        const at = `${path}[${index}]`
        const name = nameOf(item, index)
        const bad = problemsAt(all, at, true).length > 0
        return (
          <div
            // biome-ignore lint/suspicious/noArrayIndexKey: entries have no id; the count is in the key so that removing one starts the rest anew
            key={`${list.length}:${index}`}
            className="flex items-start rounded-md border border-[var(--db-border)]"
          >
            <details open={opened === index || bad || undefined} className="group min-w-0 flex-1">
              <summary className="flex min-h-8 cursor-pointer list-none items-center gap-1 px-2 text-sm">
                <ChevronRight
                  size={14}
                  aria-hidden="true"
                  className="shrink-0 transition-transform group-open:rotate-90"
                />
                <span className="min-w-0 truncate">{name}</span>
                {bad ? (
                  <TriangleAlert
                    size={14}
                    aria-label={text.editorHasProblem}
                    className="shrink-0 text-[var(--db-danger)]"
                  />
                ) : null}
              </summary>
              <div className="space-y-4 px-2 pt-1 pb-3">
                <ObjectFields
                  path={at}
                  hint={hint}
                  schema={items}
                  value={item}
                  root={root}
                  scope={scope}
                  onChange={(next, key) =>
                    write(
                      list.map((other, place) => (place === index ? next : other)),
                      key,
                    )
                  }
                />
                <Problems list={problemsAt(all, at, false)} />
              </div>
            </details>
            <ListButtons
              name={name}
              index={index}
              count={list.length}
              onMove={(to) => {
                setOpened(undefined)
                write(moved(list, index, to))
              }}
              onRemove={() => {
                setOpened(undefined)
                write(list.filter((_, place) => place !== index))
              }}
            />
          </div>
        )
      })}
      {byField ? (
        free.length > 0 ? (
          <Select
            data-list-add
            aria-label={`${label}: ${text.editorAddField}`}
            value=""
            onChange={(event) => event.target.value && add({ fieldId: event.target.value })}
          >
            <option value="">{text.editorAddField}</option>
            {free.map((field: Field) => (
              <option key={field.id} value={field.id}>
                {field.name}
              </option>
            ))}
          </Select>
        ) : null
      ) : (
        <Button
          data-list-add
          variant="quiet"
          onClick={() => add(emptyItem(items, hint, tables[0]?.id, text))}
        >
          <Plus size={14} aria-hidden="true" />
          {text.editorAddItem}
        </Button>
      )}
    </Group>
  )
}

/** A new entry of a list: its choices at their first option, its names to be written. */
function emptyItem(
  schema: PropSchema,
  hint: string,
  tableId: string | undefined,
  text: PageMessages,
): Props {
  // A link opens a table until something else is chosen.
  if (alternatives[hint]?.includes('tableId') && tableId) return { tableId }
  const item: Props = {}
  for (const name of schema.required ?? []) {
    const prop = schema.properties?.[name]
    if (prop?.enum) item[name] = prop.enum[0]
    else if (prop?.type === 'array') item[name] = []
    else if (prop?.type === 'string') item[name] = text.editorNewItem
  }
  return item
}

/** The filter editor of views, where a value can also be a variable of the page. */
function FilterInput({
  fields,
  value,
  onChange,
}: {
  fields: readonly Field[]
  value: Filter | undefined
  onChange: (value: Filter | undefined) => void
}) {
  const text = usePageText()
  const { variables, users } = useEditorKit()
  const { revision } = useBlockKit()
  if (fields.length === 0) return null
  return (
    <GridFilters
      key={revision}
      fields={fields}
      filter={value}
      users={users as GridUser[]}
      onChange={onChange}
      wrapValue={(field, current, change, input) => {
        const fits = field
          ? [...builtins, ...variables].filter((variable) => comparable(variable, field))
          : []
        const name = current.startsWith(variableMark) ? current.slice(1) : undefined
        if (fits.length === 0 && name === undefined) return input
        return (
          <div className="grid gap-1.5">
            <Select
              aria-label={text.editorValueSource}
              className="!px-2 !text-xs"
              value={name ?? ''}
              onChange={(event) =>
                change(event.target.value ? variableMark + event.target.value : '')
              }
            >
              <option value="">{text.editorValueFixed}</option>
              {name !== undefined && !fits.some((variable) => variable.name === name) ? (
                <option value={name}>{name}</option>
              ) : null}
              {fits.map((variable) => (
                <option key={variable.name} value={variable.name}>
                  {variableLabel(variable.name, text)}
                </option>
              ))}
            </Select>
            {name === undefined ? input : null}
          </div>
        )
      }}
    />
  )
}

interface SortItem {
  fieldId: string
  direction: string
}

function SortInput({
  label,
  fields,
  value,
  onChange,
}: {
  label: string
  fields: readonly Field[]
  value: readonly SortItem[]
  onChange: (value: SortItem[]) => void
}) {
  const text = usePageText()
  const left = fields.filter((field) => !value.some((item) => item.fieldId === field.id))
  return (
    <div data-focus-scope className="space-y-1.5">
      {value.map((item, index) => {
        const name = fields.find((field) => field.id === item.fieldId)?.name ?? text.editorGone
        return (
          <div key={item.fieldId} className="flex items-center gap-1.5 text-sm">
            <span className="min-w-0 flex-1 truncate">{name}</span>
            <Select
              aria-label={`${label}: ${name}`}
              className="!w-auto"
              value={item.direction}
              onChange={(event) =>
                onChange(
                  value.map((other, place) =>
                    place === index ? { ...other, direction: event.target.value } : other,
                  ),
                )
              }
            >
              <option value="asc">{text.editorAscending}</option>
              <option value="desc">{text.editorDescending}</option>
            </Select>
            <ListButtons
              name={name}
              index={index}
              count={value.length}
              onMove={(to) => onChange(moved(value, index, to))}
              onRemove={() => onChange(value.filter((_, place) => place !== index))}
            />
          </div>
        )
      })}
      {left.length > 0 ? (
        <Select
          data-list-add
          aria-label={`${label}: ${text.editorAddField}`}
          value=""
          onChange={(event) =>
            event.target.value &&
            onChange([...value, { fieldId: event.target.value, direction: 'asc' }])
          }
        >
          <option value="">{text.editorAddField}</option>
          {left.map((field) => (
            <option key={field.id} value={field.id}>
              {field.name}
            </option>
          ))}
        </Select>
      ) : null}
    </div>
  )
}
