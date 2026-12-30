import {
  type GridColumn,
  type GridUser,
  getSelectOptions,
  inputNumberText,
  ownNumberPaste,
  parseClipboardCell,
} from '@deskdb/grid'
import { Plus, X } from 'lucide-react'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import type { Field, Filter } from '../lib/api/generated'
import { useRecord, useTable } from '../lib/api/queries'
import { valueTypeOf } from '../lib/fieldTypes'
import { type Messages, useI18n } from '../lib/i18n'
import { primaryField } from '../lib/links'
import { AiFilterSuggest } from './AiFilterSuggest'
import { RecordFinder } from './RecordFinder'

type Condition = { id: string; kind: 'condition'; fieldId: string; operator: string; value: string }
type Group = { id: string; kind: 'group'; operator: 'and' | 'or'; children: Node[] }
type Node = Condition | Group

const control =
  'min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1.5 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const smallButton =
  'inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const withoutValue = (operator: string) => operator === 'isEmpty' || operator === 'isNotEmpty'

// The operators of a link field that take a record. The three graph
// operators also take a depth, kept in the value as "<id>@<depth>".
const graphOperators = ['descendant_of', 'ancestor_of', 'within_links_of']
const takesRecord = (operator: string) =>
  operator === 'eq' || operator === 'neq' || graphOperators.includes(operator)
const splitRecordValue = (value: string): { record: string; depth: string } => {
  const [record = '', depth = ''] = value.split('@')
  return { record, depth }
}
/** Starts a value that is the name of a page variable, `{"var": name}` in the filter. */
export const variableMark = '\u0001'

function graphValueText(value: unknown): string | undefined {
  if (typeof value !== 'object' || value === null) return undefined
  if ('var' in value) return `${variableMark}${value.var}`
  if (!('record' in value)) return undefined
  const { record, depth } = value as { record: unknown; depth?: unknown }
  return typeof record === 'string' ? `${record}${depth ? `@${String(depth)}` : ''}` : undefined
}

function operatorsFor(field: Field | undefined): string[] {
  const operators = field?.filterOperators ?? []
  if (field?.type !== 'formula') return operators
  const type = valueTypeOf(field)
  return operators.filter((op) =>
    type === 'text'
      ? !['gt', 'gte', 'lt', 'lte'].includes(op)
      : type === 'checkbox'
        ? ['eq', 'neq', 'isEmpty', 'isNotEmpty'].includes(op)
        : !['contains', 'notContains'].includes(op),
  )
}

function nodeFromFilter(filter: Filter): Node {
  const id = crypto.randomUUID()
  if (filter.operator === 'and' || filter.operator === 'or') {
    return {
      id,
      kind: 'group',
      operator: filter.operator,
      children: (filter.args ?? []).map(nodeFromFilter),
    }
  }
  const value =
    typeof filter.value === 'string' && filter.value.charCodeAt(0) === 0
      ? filter.value.slice(1)
      : (graphValueText(filter.value) ?? String(filter.value ?? ''))
  return { id, kind: 'condition', fieldId: filter.fieldId ?? '', operator: filter.operator, value }
}

function toFilter(
  node: Node,
  fields: readonly Field[],
  users?: readonly GridUser[],
): Filter | undefined {
  if (node.kind === 'group') {
    const args = node.children.flatMap((child) => {
      const result = toFilter(child, fields, users)
      return result ? [result] : []
    })
    return args.length ? { operator: node.operator, args } : undefined
  }
  const field = fields.find((candidate) => candidate.id === node.fieldId)
  if (!field || !operatorsFor(field).includes(node.operator)) return
  const filter = { fieldId: node.fieldId, operator: node.operator }
  if (withoutValue(node.operator)) return filter
  if (!node.value.trim()) return
  if (node.value[0] === variableMark) return { ...filter, value: { var: node.value.slice(1) } }

  try {
    let value: unknown = node.value
    const type = valueTypeOf(field) ?? field.type
    if (['number', 'rating', 'checkbox'].includes(type)) {
      const options = field.type === 'number' ? (field.options ?? undefined) : undefined
      const column = { id: field.id, name: field.name, type, options }
      value = parseClipboardCell(node.value, column as GridColumn, users)
    }
    if (type === 'link' && graphOperators.includes(node.operator)) {
      const { record, depth } = splitRecordValue(node.value)
      const levels = Number.parseInt(depth, 10)
      value = levels > 0 ? { record, depth: levels } : record
    }
    return { ...filter, value }
  } catch {
    return undefined
  }
}

function defaultOperator(field: Field | undefined): string {
  const options = operatorsFor(field)
  if (options.includes('contains')) return 'contains'
  return options.find((op) => !withoutValue(op)) ?? options[0] ?? ''
}

function updateNode(root: Group, id: string, change: (node: Node) => Node | null): Group {
  if (root.id === id) return (change(root) as Group | null) ?? root
  return {
    ...root,
    children: root.children.flatMap((node) => {
      const updated =
        node.id === id ? change(node) : node.kind === 'group' ? updateNode(node, id, change) : node
      return updated ? [updated] : []
    }),
  }
}

function operatorLabel(operator: string, t: Messages): string {
  switch (operator) {
    case 'eq':
      return t.gridFilterEq
    case 'neq':
      return t.gridFilterNeq
    case 'contains':
      return t.gridFilterContains
    case 'notContains':
      return t.gridFilterNotContains
    case 'isEmpty':
      return t.gridFilterEmpty
    case 'isNotEmpty':
      return t.gridFilterNotEmpty
    case 'gt':
      return t.gridFilterGt
    case 'gte':
      return t.gridFilterGte
    case 'lt':
      return t.gridFilterLt
    case 'lte':
      return t.gridFilterLte
    case 'descendant_of':
      return t.gridFilterDescendantOf
    case 'ancestor_of':
      return t.gridFilterAncestorOf
    case 'within_links_of':
      return t.gridFilterWithinLinksOf
    default:
      return operator
  }
}

/** A record of the linked table, chosen by name instead of typed as an id. */
function LinkRecordValue({
  field,
  operator,
  value,
  onChange,
}: {
  field: Field
  operator: string
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useI18n()
  const target = field.link?.targetTableId
  const table = useTable(target)
  const primary = primaryField(table.data)
  const { record, depth } = splitRecordValue(value)
  const chosen = useRecord(target, record || undefined)
  const raw = primary ? chosen.data?.values?.[primary.id] : undefined
  const label = record ? (raw == null || raw === '' ? t.viewUntitled : String(raw)) : undefined
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {target ? (
        <RecordFinder
          tableId={target}
          primaryId={primary?.id}
          label={label ?? t.gridFilterChooseRecord}
          onPick={(picked) => onChange(depth ? `${picked.id}@${depth}` : picked.id)}
        />
      ) : null}
      {label ? <span className="text-xs">{label}</span> : null}
      {graphOperators.includes(operator) ? (
        <label className="flex items-center gap-1 text-xs">
          {t.gridFilterDepth}
          <input
            type="number"
            min={1}
            max={12}
            className={`${control} w-16`}
            value={depth}
            onChange={(e) => onChange(`${record}${e.target.value ? `@${e.target.value}` : ''}`)}
          />
        </label>
      ) : null}
    </div>
  )
}

function FilterValue({
  field,
  operator,
  value,
  onChange,
}: {
  field: Field | undefined
  operator: string
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useI18n()
  const type = valueTypeOf(field)
  if (field && type === 'link' && field.link?.targetTableId && takesRecord(operator)) {
    return <LinkRecordValue field={field} operator={operator} value={value} onChange={onChange} />
  }
  const select = type === 'singleSelect' || type === 'multiSelect'
  if (select || type === 'checkbox') {
    const choices = select
      ? getSelectOptions(field?.options)
      : [
          { id: 'true', name: t.gridBulkYes },
          { id: 'false', name: t.gridBulkNo },
        ]
    return (
      <select
        aria-label={t.gridBulkValue}
        className={control}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">{t.gridFilterChooseValue}</option>
        {choices.map((choice) => (
          <option key={choice.id} value={choice.id}>
            {choice.name}
          </option>
        ))}
      </select>
    )
  }
  return (
    <input
      aria-label={t.gridBulkValue}
      className={control}
      type={type === 'date' ? 'date' : 'text'}
      inputMode={type === 'number' || type === 'rating' ? 'decimal' : undefined}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      onPaste={(e) => {
        const next = type === 'number' ? ownNumberPaste(e) : null
        if (next === null) return
        e.preventDefault()
        onChange(next)
      }}
    />
  )
}

// A saved number is in machine form; the input shows it as the person types.
function written(node: Node, fields: readonly Field[]): Node {
  if (node.kind === 'group') {
    return { ...node, children: node.children.map((child) => written(child, fields)) }
  }
  const field = fields.find((candidate) => candidate.id === node.fieldId)
  return (valueTypeOf(field) ?? field?.type) === 'number'
    ? { ...node, value: inputNumberText(node.value) }
    : node
}

function rootOf(filter: Filter | undefined, fields: readonly Field[]): Group {
  const saved = filter && written(nodeFromFilter(filter), fields)
  return saved?.kind === 'group'
    ? saved
    : { id: crypto.randomUUID(), kind: 'group', operator: 'and', children: saved ? [saved] : [] }
}

/** A blank first row, so an empty filter opens with something to fill in. It is
 *  only local state: toFilter drops a condition without a value, so it never
 *  reaches the saved filter. */
function blankCondition(first: Field | undefined): Condition {
  return {
    id: crypto.randomUUID(),
    kind: 'condition',
    fieldId: first?.id ?? '',
    operator: defaultOperator(first),
    value: '',
  }
}

interface GridFiltersProps {
  fields: readonly Field[]
  filter?: Filter
  users?: readonly GridUser[]
  /** The table whose filter this is, which offers "Describe what you want to see". */
  aiTableId?: string
  /** Opens an empty filter with one blank row, focused (the view's filter popover). */
  startBlank?: boolean
  /** Draws a value with what else it can be, such as a variable of a page. */
  wrapValue?: (
    field: Field | undefined,
    value: string,
    onChange: (value: string) => void,
    input: ReactNode,
  ) => ReactNode
  onChange: (filter: Filter | undefined) => void
}

export function GridFilters({
  fields,
  filter,
  users,
  aiTableId,
  startBlank = false,
  wrapValue = (_field, _value, _onChange, input) => input,
  onChange,
}: GridFiltersProps) {
  const { t } = useI18n()
  const available = fields.filter((field) => field.filterOperators?.length)
  const [root, setRoot] = useState<Group>(() => {
    const initial = rootOf(filter, fields)
    return !startBlank || initial.children.length || !available[0]
      ? initial
      : { ...initial, children: [blankCondition(available[0])] }
  })
  const firstConditionId = root.children.find((node) => node.kind === 'condition')?.id
  const container = useRef<HTMLDivElement>(null)
  const seeded = useRef(startBlank && !filter && available.length > 0)
  useEffect(() => {
    if (!seeded.current) return
    seeded.current = false
    container.current?.querySelector<HTMLElement>('[data-filter-first]')?.focus()
  }, [])
  const change = (id: string, operation: (node: Node) => Node | null) => {
    const next = updateNode(root, id, operation)
    setRoot(next)
    onChange(toFilter(next, fields, users))
  }

  const add = (group: Group, kind: 'condition' | 'group') => {
    const first = available[0]
    const node: Node =
      kind === 'group'
        ? { id: crypto.randomUUID(), kind, operator: 'and', children: [] }
        : {
            id: crypto.randomUUID(),
            kind,
            fieldId: first?.id ?? '',
            operator: defaultOperator(first),
            value: '',
          }
    change(group.id, () => ({ ...group, children: [...group.children, node] }))
  }

  const renderGroup = (group: Group, depth: number) => (
    <fieldset
      className={depth ? 'space-y-2 border-l-2 border-[var(--db-border)] pl-2' : 'space-y-2'}
    >
      <div className="flex items-center justify-between gap-2">
        <select
          aria-label={t.gridFilterConjunction}
          value={group.operator}
          className={control}
          onChange={(e) =>
            change(group.id, () => ({ ...group, operator: e.target.value === 'or' ? 'or' : 'and' }))
          }
        >
          <option value="and">{t.gridFilterAll}</option>
          <option value="or">{t.gridFilterAny}</option>
        </select>
        {depth > 0 ? (
          <button
            type="button"
            className={smallButton}
            aria-label={t.gridFilterRemoveGroup}
            onClick={() => change(group.id, () => null)}
          >
            <X size={14} aria-hidden="true" />
          </button>
        ) : null}
      </div>
      {group.children.map((node) => {
        if (node.kind === 'group') return <div key={node.id}>{renderGroup(node, depth + 1)}</div>
        const current = fields.find((field) => field.id === node.fieldId)
        const operators = operatorsFor(current)
        const setValue = (value: string) => change(node.id, () => ({ ...node, value }))
        return (
          <div
            key={node.id}
            className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-1.5"
          >
            <select
              aria-label={t.fieldName}
              data-filter-first={node.id === firstConditionId ? '' : undefined}
              className={control}
              value={node.fieldId}
              onChange={(e) => {
                const field = fields.find((item) => item.id === e.target.value)
                change(node.id, () => ({
                  ...node,
                  fieldId: field?.id ?? '',
                  operator: defaultOperator(field),
                  value: '',
                }))
              }}
            >
              {!current ? <option value={node.fieldId}>{t.gridBulkChooseField}</option> : null}
              {available.map((field) => (
                <option key={field.id} value={field.id}>
                  {field.name}
                </option>
              ))}
            </select>
            <select
              aria-label={t.gridFilterOperator}
              className={control}
              value={node.operator}
              onChange={(e) => change(node.id, () => ({ ...node, operator: e.target.value }))}
            >
              {operators.map((op) => (
                <option key={op} value={op}>
                  {operatorLabel(op, t)}
                </option>
              ))}
            </select>
            <button
              type="button"
              aria-label={t.gridFilterRemoveCondition}
              className={smallButton}
              onClick={() => change(node.id, () => null)}
            >
              <X size={14} aria-hidden="true" />
            </button>
            {withoutValue(node.operator) ? null : (
              <div className="col-span-2 grid">
                {wrapValue(
                  current,
                  node.value,
                  setValue,
                  current &&
                    ['collaborator', 'createdBy', 'lastModifiedBy'].includes(current.type) ? (
                    <select
                      aria-label={t.gridBulkValue}
                      className={control}
                      value={node.value}
                      onChange={(e) => setValue(e.target.value)}
                    >
                      <option value="">{t.gridFilterChooseValue}</option>
                      {(users ?? []).map((user) => (
                        <option key={user.id} value={user.id}>
                          {user.name}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <FilterValue
                      field={current}
                      operator={node.operator}
                      value={node.value}
                      onChange={setValue}
                    />
                  ),
                )}
              </div>
            )}
          </div>
        )
      })}
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          className={smallButton}
          disabled={!available.length || group.children.length >= 50}
          onClick={() => add(group, 'condition')}
        >
          <Plus size={14} aria-hidden="true" />
          {t.gridFilterAddCondition}
        </button>
        {depth < 7 ? (
          <button
            type="button"
            className={smallButton}
            disabled={group.children.length >= 50}
            onClick={() => add(group, 'group')}
          >
            {t.gridFilterAddGroup}
          </button>
        ) : null}
      </div>
    </fieldset>
  )

  return (
    <div ref={container} className="space-y-3">
      {aiTableId ? (
        <AiFilterSuggest
          tableId={aiTableId}
          fields={fields}
          users={users}
          operatorLabel={(operator) => operatorLabel(operator, t)}
          onApply={(suggested) => {
            const next = rootOf(suggested, fields)
            setRoot(next)
            onChange(toFilter(next, fields, users))
          }}
        />
      ) : null}
      {renderGroup(root, 0)}
    </div>
  )
}
