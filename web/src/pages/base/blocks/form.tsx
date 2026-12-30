// A form that adds a record through the records API, as the viewer. The
// server checks permissions and the table's rules; the form asks for what it
// marks as required before it sends anything.
import type { GridColumn } from '@deskdb/grid'
import { useQueries } from '@tanstack/react-query'
import { type FormEvent, useId, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import {
  type DraftValue,
  FormField as FieldInput,
  focusFirstInvalid,
  initialValue,
  writeValue,
} from '../../../components/form/FormField'
import { RecordFinder } from '../../../components/RecordFinder'
import { Button } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import type { Field, Table } from '../../../lib/api/generated'
import {
  tableOptions,
  useBase,
  useCreateRecords,
  useTable,
  useWorkspaceMembers,
} from '../../../lib/api/queries'
import { toGridColumn } from '../../../lib/fieldTypes'
import { useI18n } from '../../../lib/i18n'
import { usePermissionsIn } from '../../../lib/permissions'
import { usePageText } from '../../../locales/pages'
import { RecordChip } from '../RecordChip'
import { useBlockPage } from './context'
import { primaryField } from './recordLabel'
import type { BlockProps } from './schema.gen'
import type { BlockComponentProps } from './types'

export const grows = true
/** The server says how many fields of the stored form start with a value. */
export const hasData = true

type Setting = BlockProps['form']['fields'][number]

interface Entry {
  setting: Setting
  field: Field
  column: GridColumn
  required: boolean
  /** The table a link or reference field points at. */
  target?: Table
}

/** What an import puts in the place of a person or record that it does not bring. */
const GONE = '00000000-0000-0000-0000-000000000000'

/** A default as the field's input takes it; `{"var": name}` is the variable's value. */
function defaultOf(field: Field, value: unknown, variables: Readonly<Record<string, unknown>>) {
  const name = value && typeof value === 'object' && 'var' in value ? String(value.var) : undefined
  // A person or record that a copy of the page does not have is no default.
  if (name === undefined) {
    return value === undefined || value === GONE ? field.defaultValue : value
  }
  const set = variables[name]
  // A day becomes the start of that day where the viewer is.
  if (field.type === 'dateTime' && typeof set === 'string' && set.length === 10) {
    return `${set}T00:00`
  }
  return set
}

const targetOf = (field: Field): string | undefined =>
  field.type === 'link'
    ? field.link?.targetTableId
    : field.type === 'reference'
      ? (field.options as { tableId?: string } | null)?.tableId
      : undefined

/** The fields of the block that the viewer can fill in, in its order. */
function entriesOf(
  table: Table,
  tables: readonly Table[],
  settings: readonly Setting[],
  variables: Readonly<Record<string, unknown>>,
): Entry[] {
  return settings.flatMap((setting): Entry[] => {
    const field = table.fields?.find((candidate) => candidate.id === setting.fieldId)
    if (!field || field.readOnly || field.access === 'read_only' || field.type === 'attachment') {
      return []
    }
    const targetId = targetOf(field)
    const target = tables.find((candidate) => candidate.id === targetId)
    if (targetId && !target) return []
    const column = toGridColumn(
      { ...field, defaultValue: defaultOf(field, setting.default, variables) },
      { name: setting.label || field.name },
    )
    const tableRequires =
      field.required && field.defaultValue == null && table.storage.timeFieldId !== field.id
    return [
      { setting, field, column, target, required: Boolean(setting.required) || tableRequires },
    ]
  })
}

const linked = (value: unknown): string[] =>
  (Array.isArray(value) ? value : [value]).filter(
    (item): item is string => typeof item === 'string' && item !== '',
  )

function RecordInput({
  entry,
  value,
  invalid,
  onChange,
}: {
  entry: Entry & { target: Table }
  value: string[]
  invalid: boolean
  onChange: (value: string[]) => void
}) {
  const { t } = useI18n()
  const id = useId()
  const errorId = `${id}-error`
  const inputs = useRef<HTMLDivElement>(null)
  const { field, target, setting, required } = entry
  const label = setting.label || field.name
  const help = setting.help || field.description
  const many = field.type === 'link'
  return (
    <fieldset
      aria-labelledby={id}
      aria-describedby={invalid ? errorId : undefined}
      aria-invalid={invalid}
      className="min-w-0 space-y-1.5"
    >
      <p id={id} className="text-sm font-medium">
        {label}
        {required ? (
          <>
            <span className="ml-1 text-[var(--db-danger)]" aria-hidden="true">
              *
            </span>
            <span className="sr-only"> ({t.formRequired})</span>
          </>
        ) : null}
      </p>
      {help ? <p className="text-xs text-[var(--db-text-muted)]">{help}</p> : null}
      <div ref={inputs} className="flex flex-wrap items-center gap-2">
        {value.map((recordId) => (
          <RecordChip
            key={recordId}
            table={target}
            recordId={recordId}
            onRemove={() => {
              // The chip goes: the focus moves to where another is chosen.
              inputs.current?.querySelector('input')?.focus()
              onChange(value.filter((item) => item !== recordId))
            }}
          />
        ))}
        {/* Enter picks a record here; it never sends the form. */}
        {/* biome-ignore lint/a11y/noStaticElementInteractions: only stops the submit */}
        <div onKeyDown={(event) => event.key === 'Enter' && event.preventDefault()}>
          <RecordFinder
            tableId={target.id}
            primaryId={primaryField(target)?.id}
            label={label}
            exclude={new Set(value)}
            onPick={(record) => onChange(many ? [...value, record.id] : [record.id])}
          />
        </div>
      </div>
      {invalid ? (
        <p id={errorId} className="text-xs text-[var(--db-danger)]">
          {t.formFieldRequired}
        </p>
      ) : null}
    </fieldset>
  )
}

export default function FormBlock({
  props,
  result,
  variables,
  setVariable,
}: BlockComponentProps<'form'>) {
  const { t } = useI18n()
  const text = usePageText()
  const { baseId } = useBlockPage()
  const base = useBase(baseId)
  const workspaceId = base.data?.workspaceId
  const permissions = usePermissionsIn(workspaceId, base.data)
  const own = useTable(props.tableId)
  const members = useWorkspaceMembers(workspaceId).data ?? undefined
  const table = own.data
  const create = useCreateRecords(table?.id ?? '')
  // Only what was typed; everything else follows its default, variables included.
  const [draft, setDraft] = useState<Record<string, DraftValue>>({})
  const [invalid, setInvalid] = useState<ReadonlySet<string>>(new Set())
  const [error, setError] = useState<string>()
  const [done, setDone] = useState(false)
  // The tables that link fields point at. One the viewer cannot see fails.
  const targetIds = (props.fields ?? []).flatMap((setting) => {
    const field = table?.fields?.find((candidate) => candidate.id === setting.fieldId)
    const id = field && targetOf(field)
    return id ? [id] : []
  })
  const targetQueries = useQueries({
    queries: [...new Set(targetIds)].map((id) => ({ ...tableOptions(id), retry: false })),
  })
  const targets = targetQueries.flatMap((query) => query.data ?? [])
  const targetsLoading = targetQueries.some((query) => query.isLoading)

  const muted = (children: string) => (
    <p className="flex min-h-12 items-center text-sm text-[var(--db-text-muted)]">{children}</p>
  )
  if (!table) return muted(own.isLoading ? t.loading : text.pageNotAvailable)
  const entries = entriesOf(table, targets, props.fields ?? [], variables)
  // A field with a value of its own that this viewer lost: without it the form
  // would add something else than the page says.
  const defaults = (result as { defaults?: number } | undefined)?.defaults ?? 0
  const kept = entries.filter((entry) => entry.setting.default !== undefined).length
  // Until the tables of link fields are read, their entries are missing too.
  if (targetsLoading) return muted(t.loading)
  if (kept < defaults) return muted(text.pageFormUnavailable)
  if (entries.length === 0 || !permissions.can('records.write')) {
    return muted(base.isLoading ? t.loading : text.pageFormReadOnly)
  }
  const inputOf = (entry: Entry): DraftValue =>
    draft[entry.field.id] ??
    (entry.target ? linked(entry.column.defaultValue) : initialValue(entry.column))

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const form = event.currentTarget as HTMLFormElement
    if (create.isPending) return
    setError(undefined)
    setDone(false)
    const values: Record<string, unknown> = {}
    const wrong = new Set<string>()
    for (const entry of entries) {
      const { field, column, required } = entry
      const input = inputOf(entry)
      try {
        const value = entry.target
          ? field.type === 'link'
            ? input
            : (linked(input)[0] ?? null)
          : writeValue(column, input, members)
        const empty =
          value == null ||
          (typeof value === 'string' && !value.trim()) ||
          (Array.isArray(value) && value.length === 0)
        if (!empty) values[field.id] = value
        else if (required && (entry.setting.required || field.defaultValue == null)) {
          wrong.add(field.id)
        }
      } catch {
        wrong.add(field.id)
      }
    }
    // Rendered at once, so that the marked field can take the focus.
    flushSync(() => setInvalid(wrong))
    if (wrong.size) {
      setError(t.formFixFields)
      focusFirstInvalid(form)
      return
    }
    try {
      const [record] = await create.mutateAsync({ records: [{ values }] })
      setDraft({})
      setDone(true)
      if (props.after === 'set_variable' && props.variable && record) {
        setVariable(props.variable, record.id)
      }
    } catch (error) {
      setError(describeError(error))
    }
  }

  const change = (fieldId: string) => (value: DraftValue) => {
    setDone(false)
    setDraft((current) => ({ ...current, [fieldId]: value }))
  }
  const after = props.after ?? 'message'

  return (
    <form
      noValidate
      onSubmit={submit}
      className="space-y-3 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3"
    >
      {props.title ? <p className="break-words text-sm font-semibold">{props.title}</p> : null}
      {entries.map((entry) =>
        entry.target ? (
          <RecordInput
            key={entry.field.id}
            entry={{ ...entry, target: entry.target }}
            value={linked(inputOf(entry))}
            invalid={invalid.has(entry.field.id)}
            onChange={change(entry.field.id)}
          />
        ) : (
          <FieldInput
            key={entry.field.id}
            field={entry.column}
            label={entry.column.name}
            help={entry.setting.help || entry.field.description}
            required={entry.required}
            invalid={invalid.has(entry.field.id)}
            value={inputOf(entry)}
            users={members}
            onChange={change(entry.field.id)}
          />
        ),
      )}
      {error ? (
        <p role="alert" className="whitespace-pre-line text-sm text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
      <div className="flex flex-wrap items-center gap-3">
        {/* Not disabled while sending: that would drop the focus. */}
        <Button type="submit" aria-disabled={create.isPending} className="aria-disabled:opacity-50">
          {props.submitLabel || text.pageFormSubmit}
        </Button>
        <p role="status" className={after === 'message' ? 'text-sm' : 'sr-only'}>
          {done ? (after === 'message' && props.message) || text.pageFormDone : ''}
        </p>
      </div>
    </form>
  )
}
