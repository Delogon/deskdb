// Choosing what a property names, by name instead of by id.

import { ArrowDown, ArrowUp, X } from 'lucide-react'
import type { ReactNode } from 'react'
import { useRef, useState } from 'react'
import { Button, Select, TextInput } from '../../../components/ui'
import { useAutomations } from '../../../lib/api/automations'
import type { Field } from '../../../lib/api/generated'
import type { PageVariable } from '../../../lib/api/pages'
import { useBaseOverview, useTable } from '../../../lib/api/queries'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { useBasePages } from './api'
import { useBlockKit, useEditorKit } from './context'
import { keepInList } from './focus'
import { wantsRecord } from './hints'
import { Row } from './Row'
import { SoftButton } from './SoftButton'
import type { Scope } from './schema'
import { freeName, isBuiltin, namePattern } from './variables'

type Wiring = { id?: string; 'aria-describedby'?: string; 'aria-invalid'?: boolean }

interface Choice {
  id: string
  name: string
}

/** A select of named things. A chosen one that is gone stays listed, so that it can be seen. */
export function Pick({
  value,
  choices,
  required = false,
  loading = false,
  emptyLabel,
  children,
  onChange,
  ...wiring
}: Wiring & {
  value: string | undefined
  choices: readonly Choice[]
  required?: boolean
  loading?: boolean
  emptyLabel?: string
  children?: ReactNode
  onChange: (id: string | undefined) => void
}) {
  const text = usePageText()
  const known = !value || choices.some((choice) => choice.id === value)
  return (
    <Select
      {...wiring}
      value={value ?? ''}
      onChange={(event) => onChange(event.target.value || undefined)}
    >
      <option value="" disabled={required && Boolean(value)}>
        {emptyLabel ?? (required ? text.editorChoose : text.editorNone)}
      </option>
      {known ? null : <option value={value}>{loading ? '…' : text.editorGone}</option>}
      {choices.map((choice) => (
        <option key={choice.id} value={choice.id}>
          {choice.name}
        </option>
      ))}
      {children}
    </Select>
  )
}

interface PickerProps extends Wiring {
  value: string | undefined
  required?: boolean
  onChange: (id: string | undefined) => void
}

export function TablePicker(props: PickerProps) {
  return <Pick {...props} choices={useEditorKit().tables} />
}

export function PagePicker(props: PickerProps) {
  const pages = useBasePages(useEditorKit().baseId)
  return <Pick {...props} choices={pages.data ?? []} loading={pages.isLoading} />
}

export function AutomationPicker(props: PickerProps) {
  const text = usePageText()
  const automations = useAutomations(useEditorKit().baseId, true)
  const choices = (automations.data ?? []).filter(
    (automation) => automation.trigger.type === 'button.pressed',
  )
  return (
    <Pick
      {...props}
      choices={choices}
      loading={automations.isLoading}
      emptyLabel={automations.data && choices.length === 0 ? text.editorNoAutomations : undefined}
    />
  )
}

/** The shared views of a table, or of all tables when there is none. */
export function ViewPicker({ tableId, ...props }: PickerProps & { tableId: string | undefined }) {
  const overview = useBaseOverview(useEditorKit().baseId)
  const choices = (overview.data?.tables ?? [])
    .filter((table) => !tableId || table.id === tableId)
    .flatMap((table) =>
      (table.views ?? [])
        .filter((view) => !view.personal)
        .map((view) => ({
          id: view.id,
          name: tableId ? view.name : `${table.name}: ${view.name}`,
        })),
    )
  return <Pick {...props} choices={choices} loading={overview.isLoading} />
}

export function FieldPicker({
  fields,
  ...props
}: PickerProps & { fields: readonly Field[] | undefined }) {
  const text = usePageText()
  return (
    <Pick
      {...props}
      choices={fields ?? []}
      loading={!fields}
      emptyLabel={fields && fields.length === 0 ? text.editorNoField : undefined}
    />
  )
}

export function ListButtons({
  name,
  index,
  count,
  onMove,
  onRemove,
}: {
  name: string
  index: number
  count: number
  onMove: (to: number) => void
  onRemove: () => void
}) {
  const text = usePageText()
  return (
    <span className="flex shrink-0">
      <SoftButton
        variant="icon"
        aria-label={fill(text.editorItemUp, { name })}
        data-list="up"
        off={index === 0}
        onClick={(event) => {
          keepInList(event.currentTarget, 'up', index - 1)
          onMove(index - 1)
        }}
      >
        <ArrowUp size={14} aria-hidden="true" />
      </SoftButton>
      <SoftButton
        variant="icon"
        aria-label={fill(text.editorItemDown, { name })}
        data-list="down"
        off={index === count - 1}
        onClick={(event) => {
          keepInList(event.currentTarget, 'down', index + 1)
          onMove(index + 1)
        }}
      >
        <ArrowDown size={14} aria-hidden="true" />
      </SoftButton>
      <SoftButton
        variant="icon"
        aria-label={fill(text.editorItemRemove, { name })}
        data-list="remove"
        onClick={(event) => {
          keepInList(event.currentTarget, 'remove')
          onRemove()
        }}
      >
        <X size={14} aria-hidden="true" />
      </SoftButton>
    </span>
  )
}

export function moved<T>(list: readonly T[], from: number, to: number): T[] {
  const next = [...list]
  const [item] = next.splice(from, 1)
  if (item !== undefined) next.splice(to, 0, item)
  return next
}

/** Several fields in an order. */
export function FieldsPicker({
  label,
  value,
  fields,
  onChange,
}: {
  label: string
  value: readonly string[]
  fields: readonly Field[]
  onChange: (value: string[]) => void
}) {
  const text = usePageText()
  const left = fields.filter((field) => !value.includes(field.id))
  return (
    <div data-focus-scope className="space-y-1.5">
      {value.length > 0 ? (
        <ul className="divide-y divide-[var(--db-border-subtle)] rounded-md border border-[var(--db-border)]">
          {value.map((id, index) => {
            const name = fields.find((field) => field.id === id)?.name ?? text.editorGone
            return (
              <li key={id} className="flex items-center gap-1 py-0.5 pr-1 pl-2.5 text-sm">
                <span className="min-w-0 flex-1 truncate">{name}</span>
                <ListButtons
                  name={name}
                  index={index}
                  count={value.length}
                  onMove={(to) => onChange(moved(value, index, to))}
                  onRemove={() => onChange(value.filter((other) => other !== id))}
                />
              </li>
            )
          })}
        </ul>
      ) : null}
      {left.length > 0 ? (
        <Select
          data-list-add
          aria-label={`${label}: ${text.editorAddField}`}
          value=""
          onChange={(event) => {
            if (event.target.value === '*') onChange([...value, ...left.map((field) => field.id)])
            else if (event.target.value) onChange([...value, event.target.value])
          }}
        >
          <option value="">{text.editorAddField}</option>
          {left.length > 1 ? <option value="*">{text.editorAddAllFields}</option> : null}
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

/** The words for a type of variable. */
export function useVariableTypes(): Record<PageVariable['type'], string> {
  const text = usePageText()
  return {
    select: text.editorTypeSelect,
    person: text.editorTypePerson,
    dateRange: text.editorTypeRange,
    text: text.editorTypeText,
    checkbox: text.editorTypeCheckbox,
    record: text.editorTypeRecord,
    number: text.editorTypeNumber,
    date: text.editorTypeDate,
  }
}

/** What a variable is about: its type, and the table and field that this needs. */
export function VariableKind({
  value,
  types,
  onChange,
}: {
  value: PageVariable
  types: readonly PageVariable['type'][]
  onChange: (value: PageVariable) => void
}) {
  const text = usePageText()
  const names = useVariableTypes()
  const needsTable = value.type === 'record' || value.type === 'select'
  const table = useTable(value.type === 'select' ? value.tableId : undefined)
  const options = table.data?.fields?.filter((field) =>
    ['singleSelect', 'multiSelect'].includes(field.type),
  )
  return (
    <div className="space-y-3">
      <Row label={text.editorVariableType}>
        <Pick
          required
          value={value.type}
          choices={types.map((type) => ({ id: type, name: names[type] }))}
          onChange={(type) => {
            const next: PageVariable = {
              name: value.name,
              type: (type ?? value.type) as PageVariable['type'],
            }
            if (next.type === 'record' || next.type === 'select') next.tableId = value.tableId
            onChange(next)
          }}
        />
      </Row>
      {needsTable ? (
        <Row label={text.editorTable}>
          <TablePicker
            required
            value={value.tableId}
            onChange={(tableId) =>
              onChange({ name: value.name, type: value.type, ...(tableId && { tableId }) })
            }
          />
        </Row>
      ) : null}
      {value.type === 'select' && value.tableId ? (
        <Row label={text.editorField}>
          <FieldPicker
            required
            fields={options}
            value={value.fieldId}
            onChange={(fieldId) =>
              onChange({
                name: value.name,
                type: value.type,
                tableId: value.tableId,
                ...(fieldId && { fieldId }),
              })
            }
          />
        </Row>
      ) : null}
    </div>
  )
}

export const variableReady = (variable: PageVariable) =>
  variable.type === 'record'
    ? Boolean(variable.tableId)
    : variable.type !== 'select' || Boolean(variable.fieldId)

/** What a new variable is called: after its field or its table. */
export function useVariableName() {
  const { tables, variables } = useEditorKit()
  const names = useVariableTypes()
  return (variable: PageVariable, field?: Field) =>
    freeName(
      field?.name ??
        tables.find((table) => table.id === variable.tableId)?.name ??
        names[variable.type],
      variables,
    )
}

/** Why a variable cannot have this name, or undefined. */
export function useNameProblem() {
  const text = usePageText()
  const { variables } = useEditorKit()
  return (name: string, own?: string) => {
    if (name === own) return undefined
    if (!namePattern.test(name)) return text.editorVariableNameBad
    return isBuiltin(name) || variables.some((other) => other.name === name)
      ? fill(text.editorVariableNameTaken, { name })
      : undefined
  }
}

/** Declares a variable and hands back its name. */
export function NewVariable({
  types,
  onCreate,
  onCancel,
}: {
  types: readonly PageVariable['type'][]
  onCreate: (variable: PageVariable) => void
  onCancel?: () => void
}) {
  const { t } = useI18n()
  const text = usePageText()
  const nameFor = useVariableName()
  const [draft, setDraft] = useState<PageVariable>({ name: '', type: types[0] ?? 'text' })
  const [name, setName] = useState<string>()
  const table = useTable(draft.type === 'select' ? draft.tableId : undefined)
  const field = table.data?.fields?.find((candidate) => candidate.id === draft.fieldId)
  const suggested = nameFor(draft, field)
  const refused = useNameProblem()(name?.trim() || suggested)
  return (
    <div className="space-y-3 rounded-md border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
      <VariableKind value={draft} types={types} onChange={setDraft} />
      <Row
        label={text.editorVariableName}
        help={text.editorVariableNameHelp}
        problems={refused ? [{ code: 'invalid', path: 'name', message: refused }] : []}
      >
        <TextInput
          value={name ?? suggested}
          maxLength={32}
          onChange={(event) => setName(event.target.value)}
        />
      </Row>
      <div className="flex gap-2">
        <Button
          disabled={!variableReady(draft) || Boolean(refused)}
          onClick={() => onCreate({ ...draft, name: name?.trim() || suggested })}
        >
          {text.editorCreateVariable}
        </Button>
        {onCancel ? (
          <Button variant="quiet" onClick={onCancel}>
            {t.cancel}
          </Button>
        ) : null}
      </div>
    </div>
  )
}

/** One of the page's variables, or a new one. */
export function VariablePicker({
  path,
  scope,
  value,
  required,
  fits,
  types,
  onChange,
  ...wiring
}: PickerProps & {
  /** The property, as the hints name it. */
  path: string
  scope: Scope
  fits: (variable: PageVariable) => boolean
  /** The types that a new variable can have. */
  types: readonly PageVariable['type'][]
}) {
  const text = usePageText()
  const { variables, addVariable, addFilterFor, isSet } = useEditorKit()
  const { blockId } = useBlockKit()
  const nameFor = useVariableName()
  const [creating, setCreating] = useState(false)
  const self = useRef<HTMLDivElement>(null)
  /** What was pressed goes: the choice above it has the focus then. */
  const back = () => self.current?.querySelector('select')?.focus()
  const record = wantsRecord(path)
  const choices = variables.filter(fits).map(({ name }) => ({ id: name, name }))
  const chosen = variables.find((variable) => variable.name === value)
  const lonely =
    record && chosen?.type === 'record' && chosen.default === undefined && !isSet(chosen.name)
  const pickNew = () => {
    if (!record) {
      setCreating(true)
      return
    }
    if (!scope.tableId) return
    const variable: PageVariable = { name: '', type: 'record', tableId: scope.tableId }
    variable.name = nameFor(variable)
    onChange(variable.name)
    addVariable(variable)
  }
  return (
    <div ref={self} className="space-y-2">
      <Select
        {...wiring}
        value={value ?? ''}
        onChange={(event) => {
          if (event.target.value === '+') pickNew()
          else onChange(event.target.value || undefined)
        }}
      >
        <option value="" disabled={required && Boolean(value)}>
          {required ? text.editorChoose : text.editorNone}
        </option>
        {value && !choices.some((choice) => choice.id === value) ? (
          <option value={value}>{value}</option>
        ) : null}
        {choices.map((choice) => (
          <option key={choice.id} value={choice.id}>
            {choice.name}
          </option>
        ))}
        {record && !scope.tableId ? null : <option value="+">{text.editorNewVariable}</option>}
      </Select>
      {creating ? (
        <NewVariable
          types={types}
          onCancel={() => {
            back()
            setCreating(false)
          }}
          onCreate={(variable) => {
            back()
            onChange(variable.name)
            addVariable(variable)
            setCreating(false)
          }}
        />
      ) : null}
      {lonely && !path.endsWith('.select') && path !== 'form.variable' ? (
        <div className="space-y-1.5 rounded-md bg-[var(--db-surface-muted)] p-2 text-xs">
          <p>{text.editorNothingSets}</p>
          <Button
            variant="quiet"
            className="!text-xs"
            onClick={() => {
              back()
              addFilterFor(chosen.name, blockId)
            }}
          >
            {text.editorAddFilterFor}
          </Button>
        </div>
      ) : null}
    </div>
  )
}
