// Values as a block or a variable holds them: fixed, or the value of a variable.
import { getSelectOptions } from '@deskdb/grid'
import { useRef, useState } from 'react'
import {
  type DraftValue,
  FormField as FieldInput,
  initialValue,
  writeValue,
} from '../../../components/form/FormField'
import { RecordFinder } from '../../../components/RecordFinder'
import { Select, TextInput } from '../../../components/ui'
import type { Field } from '../../../lib/api/generated'
import type { PageVariable } from '../../../lib/api/pages'
import { useTable } from '../../../lib/api/queries'
import { fieldOptions, toGridColumn } from '../../../lib/fieldTypes'
import { primaryField } from '../../../lib/links'
import { usePageText } from '../../../locales/pages'
import { RecordChip } from '../RecordChip'
import { variableName } from '../recordBlocks/emptyText'
import { useBlockKit, useEditorKit } from './context'
import { builtins, sameKind, targetTableOf, writable } from './variables'

/** Chooses one record, or several, of a table by name. */
export function RecordValue({
  tableId,
  label,
  value,
  many = false,
  onChange,
}: {
  tableId: string | undefined
  label: string
  value: readonly string[]
  many?: boolean
  onChange: (value: string[]) => void
}) {
  const table = useTable(tableId)
  const self = useRef<HTMLDivElement>(null)
  if (!table.data) return null
  return (
    <div ref={self} className="flex flex-wrap items-center gap-2">
      {value.map((id) => (
        <RecordChip
          key={id}
          table={table.data}
          recordId={id}
          onRemove={() => {
            // The chip goes; the search field takes the focus.
            self.current?.querySelector('input')?.focus()
            onChange(value.filter((item) => item !== id))
          }}
        />
      ))}
      <RecordFinder
        tableId={table.data.id}
        primaryId={primaryField(table.data)?.id}
        label={label}
        exclude={new Set(value)}
        onPick={(record) => onChange(many ? [...value, record.id] : [record.id])}
      />
    </div>
  )
}

const asList = (value: unknown): string[] =>
  (Array.isArray(value) ? value : [value]).filter(
    (item): item is string => typeof item === 'string' && item !== '',
  )

/** A fixed value of a field, with the field's own input. */
function FixedFieldValue({
  field,
  label,
  value,
  onChange,
}: {
  field: Field
  label: string
  value: unknown
  onChange: (value: unknown) => void
}) {
  const { users } = useEditorKit()
  const column = toGridColumn({ ...field, defaultValue: value })
  const [draft, setDraft] = useState<DraftValue>(() => initialValue(column))
  const [invalid, setInvalid] = useState(false)
  const target = targetTableOf(field)
  if (target) {
    const many = field.type === 'link'
    return (
      <RecordValue
        tableId={target}
        label={label}
        value={asList(value)}
        many={many}
        onChange={(ids) => onChange(ids.length === 0 ? undefined : many ? ids : ids[0])}
      />
    )
  }
  return (
    <FieldInput
      field={column}
      label={label}
      required={false}
      invalid={invalid}
      value={draft}
      users={users}
      onChange={(next) => {
        setDraft(next)
        try {
          const written = writeValue(column, next, users)
          setInvalid(false)
          const empty =
            written == null || written === '' || (Array.isArray(written) && !written.length)
          onChange(empty ? undefined : written)
        } catch {
          setInvalid(true)
        }
      }}
    />
  )
}

/** Fixed, or one of the variables that fit. */
function Source({
  label,
  value,
  fixed,
  variables,
  onChange,
}: {
  label: string
  /** The name of a variable, "" for none, or undefined for a fixed value. */
  value: string | undefined
  /** Whether a fixed value is possible. */
  fixed: boolean
  variables: readonly PageVariable[]
  onChange: (name: string | undefined) => void
}) {
  const text = usePageText()
  const known = !value || variables.some((variable) => variable.name === value)
  return (
    <Select
      aria-label={label}
      value={value ?? ''}
      onChange={(event) => onChange(event.target.value || undefined)}
    >
      <option value="">{fixed ? text.editorValueFixed : text.editorValueNone}</option>
      {known ? null : <option value={value}>{value}</option>}
      {variables.map(({ name }) => (
        <option key={name} value={name}>
          {variableLabel(name, text)}
        </option>
      ))}
    </Select>
  )
}

/** What a variable is called in a list of values. */
export function variableLabel(name: string, text: ReturnType<typeof usePageText>): string {
  const own: Record<string, string> = {
    me: text.editorVarMe,
    today: text.editorVarToday,
    now: text.editorVarNow,
  }
  return own[name] ?? `${text.editorVariable}: ${name}`
}

/** The value that a form starts a field with, or that a button writes. */
export function FieldValue({
  field,
  label,
  value,
  linksFixed,
  onChange,
}: {
  field: Field
  label: string
  value: unknown
  /** Whether a link can have fixed records. */
  linksFixed: boolean
  onChange: (value: unknown) => void
}) {
  const text = usePageText()
  const { variables } = useEditorKit()
  const { revision } = useBlockKit()
  const fits = [...builtins, ...variables].filter((variable) => writable(variable, field))
  const name = variableName(value)
  const fixed = linksFixed || !targetTableOf(field)
  return (
    <div className="space-y-2">
      {fits.length > 0 || name !== undefined || !fixed ? (
        <Source
          label={`${label}: ${text.editorValueSource}`}
          value={name}
          fixed={fixed}
          variables={fits}
          onChange={(chosen) => onChange(chosen ? { var: chosen } : undefined)}
        />
      ) : null}
      {name === undefined && fixed ? (
        <FixedFieldValue
          key={`${field.id}:${revision}`}
          field={field}
          label={label}
          value={value}
          onChange={onChange}
        />
      ) : null}
    </div>
  )
}

/** A fixed value of a variable: its default, or what a button sets it to. */
export function VariableValue({
  variable,
  label,
  value,
  onChange,
}: {
  variable: PageVariable
  label: string
  value: unknown
  onChange: (value: unknown) => void
}) {
  const text = usePageText()
  const { users } = useEditorKit()
  const table = useTable(variable.type === 'select' ? variable.tableId : undefined)
  const string = typeof value === 'string' ? value : ''
  switch (variable.type) {
    case 'checkbox':
      return (
        <Select
          aria-label={label}
          value={typeof value === 'boolean' ? String(value) : ''}
          onChange={(event) =>
            onChange(event.target.value ? event.target.value === 'true' : undefined)
          }
        >
          <option value="">{text.editorUnset}</option>
          <option value="true">{text.pageFilterYes}</option>
          <option value="false">{text.pageFilterNo}</option>
        </Select>
      )
    case 'dateRange': {
      const range = (value ?? {}) as { from?: string; to?: string }
      const end = (key: 'from' | 'to', name: string) => (
        <TextInput
          type="date"
          aria-label={`${label}: ${name}`}
          value={range[key] ?? ''}
          onChange={(event) => {
            const next = { ...range, [key]: event.target.value || undefined }
            onChange(next.from || next.to ? next : undefined)
          }}
        />
      )
      return (
        <div className="grid grid-cols-2 gap-2">
          {end('from', text.pageFilterFrom)}
          {end('to', text.pageFilterTo)}
        </div>
      )
    }
    case 'select': {
      const field = table.data?.fields?.find((candidate) => candidate.id === variable.fieldId)
      const chosen = asList(value)
      return (
        <Select
          aria-label={label}
          value={chosen.length > 1 ? '*' : (chosen[0] ?? '')}
          onChange={(event) => onChange(event.target.value || undefined)}
        >
          <option value="">{text.editorUnset}</option>
          {chosen.length > 1 ? <option value="*">{text.pageFilterSeveral}</option> : null}
          {getSelectOptions(field && fieldOptions(field)).map((option) => (
            <option key={option.id} value={option.id}>
              {option.name}
            </option>
          ))}
        </Select>
      )
    }
    case 'person':
      return (
        <Select
          aria-label={label}
          value={string}
          onChange={(event) => onChange(event.target.value || undefined)}
        >
          <option value="">{text.editorUnset}</option>
          <option value="me">{text.editorVarMe}</option>
          {users.map((user) => (
            <option key={user.id} value={user.id}>
              {user.name}
            </option>
          ))}
        </Select>
      )
    case 'record':
      return variable.tableId ? (
        <RecordValue
          tableId={variable.tableId}
          label={label}
          value={asList(value)}
          onChange={(ids) => onChange(ids[0])}
        />
      ) : null
    case 'number':
      return (
        <TextInput
          type="number"
          step="any"
          aria-label={label}
          value={typeof value === 'number' ? String(value) : ''}
          onChange={(event) =>
            onChange(event.target.value === '' ? undefined : event.target.valueAsNumber)
          }
        />
      )
    default:
      return (
        <TextInput
          type={variable.type === 'date' ? 'date' : 'text'}
          aria-label={label}
          value={string}
          onChange={(event) => onChange(event.target.value || undefined)}
        />
      )
  }
}

/** What a button sets a variable to: a fixed value, or another variable of its kind. */
export function SetValue({
  variable,
  label,
  value,
  onChange,
}: {
  variable: PageVariable
  label: string
  value: unknown
  onChange: (value: unknown) => void
}) {
  const text = usePageText()
  const { variables } = useEditorKit()
  const fits = [...builtins, ...variables].filter(
    (candidate) => candidate.name !== variable.name && sameKind(candidate, variable),
  )
  const name = variableName(value)
  return (
    <div className="space-y-2">
      {fits.length > 0 || name !== undefined ? (
        <Source
          label={`${label}: ${text.editorValueSource}`}
          value={name}
          fixed
          variables={fits}
          onChange={(chosen) => onChange(chosen ? { var: chosen } : undefined)}
        />
      ) : null}
      {name === undefined ? (
        <VariableValue variable={variable} label={label} value={value} onChange={onChange} />
      ) : null}
    </div>
  )
}
