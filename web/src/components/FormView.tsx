import {
  formatClipboardCell,
  type GridColumn,
  type GridUser,
  getSelectOptions,
  parseClipboardCell,
} from '@deskdb/grid'
import { ArrowDown, ArrowUp, CheckCircle2, Settings2 } from 'lucide-react'
import { type FormEvent, lazy, Suspense, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { dateTimeLocal } from '../lib/calendar'
import { fill, useI18n } from '../lib/i18n'

const RichTextEditor = lazy(() =>
  import('./RichTextEditor').then((module) => ({ default: module.RichTextEditor })),
)
const control =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] aria-invalid:border-[var(--db-danger)]'
const button =
  'inline-flex min-h-9 items-center gap-1.5 rounded-lg border border-[var(--db-border)] px-3 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'

export interface FormFieldSetting {
  fieldId: string
  label?: string
  help?: string
  required?: boolean
}

export interface FormSettings {
  fields: FormFieldSetting[]
}

type DraftValue = string | boolean | string[] | File[]
type Draft = Record<string, DraftValue>

interface FormViewProps {
  name: string
  fields: readonly GridColumn[]
  settings?: FormSettings
  users?: readonly GridUser[]
  locked: boolean
  onConfigure: (settings: FormSettings) => Promise<void>
  onCreate: (values: Record<string, unknown>) => Promise<string>
  onUpload: (recordId: string, fieldId: string, file: File) => Promise<void>
}

interface FormFieldProps {
  field: GridColumn
  label: string
  help?: string
  required: boolean
  invalid?: boolean
  value?: DraftValue
  users?: readonly GridUser[]
  onChange: (value: DraftValue) => void
}

export function acceptsFormInput(field: { readOnly?: boolean; type: string }): boolean {
  // A link names records, which a form cannot pick yet.
  return field.type === 'attachment' || (!field.readOnly && field.type !== 'link')
}

function initialValue(field: GridColumn): DraftValue {
  const value = field.defaultValue
  if (field.type === 'checkbox') return typeof value === 'boolean' ? value : false
  if (field.type === 'attachment' || field.type === 'multiSelect') {
    return Array.isArray(value)
      ? value.filter((item): item is string => typeof item === 'string')
      : []
  }
  if (field.type === 'dateTime') return dateTimeLocal(value)
  if (
    field.type === 'singleSelect' ||
    field.type === 'collaborator' ||
    (field.type === 'longText' && field.options?.richText === true)
  )
    return typeof value === 'string' ? value : ''
  return formatClipboardCell(value, field)
}

function writeValue(field: GridColumn, value: DraftValue, users?: readonly GridUser[]): unknown {
  if (typeof value !== 'string') return value
  if (field.type === 'singleSelect' || field.type === 'collaborator') return value || null
  return parseClipboardCell(
    field.type === 'dateTime' && value ? new Date(value).toISOString() : value,
    field,
    users,
  )
}

function FormField({
  field,
  label,
  help,
  required,
  invalid,
  value,
  users,
  onChange,
}: FormFieldProps) {
  const { t } = useI18n()
  const id = useId()
  const [richOpen, setRichOpen] = useState(false)
  const options = field.type === 'collaborator' ? (users ?? []) : getSelectOptions(field.options)
  const text = typeof value === 'string' ? value : ''
  const selected = Array.isArray(value)
    ? value.filter((item): item is string => typeof item === 'string')
    : []
  const describedBy = help ? `${id}-help` : undefined
  const labelText = (
    <>
      {label}
      {required ? (
        <span className="ml-1 text-[var(--db-danger)]" aria-hidden="true">
          *
        </span>
      ) : null}
    </>
  )

  if (field.type === 'multiSelect') {
    return (
      <fieldset aria-describedby={describedBy} aria-invalid={invalid} className="space-y-2">
        <legend className="text-sm font-medium">{labelText}</legend>
        {help ? (
          <p id={describedBy} className="text-xs text-[var(--db-text-muted)]">
            {help}
          </p>
        ) : null}
        <div className="flex flex-wrap gap-2">
          {options.map((option) => (
            <label
              key={option.id}
              className="flex items-center gap-1.5 rounded-md bg-[var(--db-surface-muted)] px-2 py-1 text-sm"
            >
              <input
                type="checkbox"
                checked={selected.includes(option.id)}
                onChange={(event) =>
                  onChange(
                    event.target.checked
                      ? [...selected, option.id]
                      : selected.filter((item) => item !== option.id),
                  )
                }
              />
              {option.name}
            </label>
          ))}
        </div>
      </fieldset>
    )
  }

  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium">
        {labelText}
      </label>
      {help ? (
        <p id={describedBy} className="text-xs text-[var(--db-text-muted)]">
          {help}
        </p>
      ) : null}
      {field.type === 'attachment' ? (
        <input
          id={id}
          type="file"
          multiple
          className={control}
          aria-describedby={describedBy}
          onChange={(event) => onChange(Array.from(event.currentTarget.files ?? []))}
        />
      ) : field.type === 'checkbox' ? (
        <input
          id={id}
          type="checkbox"
          aria-describedby={describedBy}
          className="size-5 accent-[var(--db-accent)]"
          checked={Boolean(value)}
          onChange={(event) => onChange(event.target.checked)}
        />
      ) : field.type === 'singleSelect' || field.type === 'collaborator' ? (
        <select
          id={id}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        >
          <option value="">{t.gridBulkEmpty}</option>
          {options.map((option) => (
            <option key={option.id} value={option.id}>
              {option.name}
            </option>
          ))}
        </select>
      ) : field.type === 'longText' && field.options?.richText === true ? (
        richOpen ? (
          <Suspense fallback={<p role="status">{t.loading}</p>}>
            <RichTextEditor
              ariaLabel={label}
              value={text}
              saveLabel={t.save}
              cancelLabel={t.cancel}
              onCommit={(next) => {
                onChange(next ?? '')
                setRichOpen(false)
              }}
              onCancel={() => setRichOpen(false)}
            />
          </Suspense>
        ) : (
          <button
            id={id}
            type="button"
            className={`${control} min-h-20 text-left`}
            aria-describedby={describedBy}
            aria-invalid={invalid}
            onClick={() => setRichOpen(true)}
          >
            {formatClipboardCell(text, field) || t.gridDrawerEditRich}
          </button>
        )
      ) : field.type === 'longText' ? (
        <textarea
          id={id}
          rows={4}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        />
      ) : (
        <input
          id={id}
          type={
            field.type === 'dateTime'
              ? 'datetime-local'
              : field.type === 'date' || field.type === 'email' || field.type === 'url'
                ? field.type
                : 'text'
          }
          inputMode={
            field.type === 'number'
              ? 'decimal'
              : field.type === 'rating'
                ? 'numeric'
                : field.type === 'phone'
                  ? 'tel'
                  : undefined
          }
          step={field.type === 'dateTime' ? '0.001' : undefined}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        />
      )}
    </div>
  )
}

interface PendingFile {
  fieldId: string
  file: File
}

interface PendingSubmission {
  id: string
  files: PendingFile[]
}

export function FormView({
  name,
  fields,
  settings,
  users,
  locked,
  onConfigure,
  onCreate,
  onUpload,
}: FormViewProps) {
  const { t } = useI18n()
  const available = fields.filter(acceptsFormInput)
  const canOmit = (field: GridColumn) => !field.required || field.defaultValue != null
  const savedFields: FormFieldSetting[] = settings
    ? [
        ...settings.fields.filter((setting) =>
          available.some((field) => field.id === setting.fieldId),
        ),
        ...available
          .filter(
            (field) =>
              !canOmit(field) && !settings.fields.some(({ fieldId }) => fieldId === field.id),
          )
          .map(({ id }) => ({ fieldId: id })),
      ]
    : available.map(({ id }) => ({ fieldId: id }))
  const [builder, setBuilder] = useState<FormFieldSetting[]>()
  const [draft, setDraft] = useState<Draft>({})
  const [invalid, setInvalid] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const [pending, setPending] = useState<PendingSubmission>()
  const [error, setError] = useState<string>()
  const fieldFor = (id: string) => available.find((field) => field.id === id)
  const changeBuilder = (id: string, values: Partial<FormFieldSetting>) =>
    setBuilder((current) =>
      current?.map((row) => (row.fieldId === id ? { ...row, ...values } : row)),
    )

  const saveSettings = async (event: FormEvent) => {
    event.preventDefault()
    if (busy || locked || !builder) return
    setBusy(true)
    setError(undefined)
    try {
      await onConfigure({ fields: builder })
      setBuilder(undefined)
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  const finishUploads = async (submission: PendingSubmission) => {
    const remaining: PendingFile[] = []
    const errors: string[] = []
    for (const entry of submission.files) {
      try {
        await onUpload(submission.id, entry.fieldId, entry.file)
      } catch (error) {
        remaining.push(entry)
        errors.push(describeError(error))
      }
    }
    if (remaining.length) {
      setPending({ ...submission, files: remaining })
      setError(errors.join('\n'))
    } else {
      setPending(undefined)
      setDone(true)
    }
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError(undefined)
    setInvalid(new Set())
    try {
      if (pending) {
        await finishUploads(pending)
        return
      }
      const values: Record<string, unknown> = {}
      const files: PendingFile[] = []
      const invalid = new Set<string>()
      for (const setting of savedFields) {
        const field = fieldFor(setting.fieldId)
        if (!field) continue
        const input = draft[field.id] ?? initialValue(field)
        if (field.type === 'attachment') {
          if (Array.isArray(input))
            for (const file of input)
              if (file instanceof File) files.push({ fieldId: field.id, file })
          continue
        }
        try {
          const value = writeValue(field, input, users)
          const empty =
            value == null ||
            (typeof value === 'string' && !value.trim()) ||
            (Array.isArray(value) && value.length === 0)
          if (empty && (field.required || setting.required)) invalid.add(field.id)
          else if (!empty || Object.hasOwn(draft, field.id)) values[field.id] = empty ? null : value
        } catch {
          invalid.add(field.id)
        }
      }
      if (invalid.size) {
        setInvalid(invalid)
        setError(t.formFixFields)
        return
      }
      await finishUploads({ id: await onCreate(values), files })
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section
      aria-label={name}
      className="h-full overflow-auto bg-[var(--db-surface-subtle)] px-4 py-6"
    >
      <div className="mx-auto max-w-xl rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-5 shadow-xs sm:p-7">
        <div className="mb-5 flex flex-wrap items-center justify-between gap-2">
          <h1 className="text-xl font-semibold">{name}</h1>
          {!locked && !pending ? (
            <button
              type="button"
              className={button}
              aria-expanded={Boolean(builder)}
              disabled={busy}
              onClick={() => {
                setError(undefined)
                setBuilder(builder ? undefined : savedFields.map((row) => ({ ...row })))
              }}
            >
              <Settings2 size={15} aria-hidden="true" />
              {builder ? t.cancel : t.formConfigure}
            </button>
          ) : null}
        </div>
        {error ? (
          <p role="alert" className="mb-4 whitespace-pre-line text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        {builder && !locked ? (
          <form onSubmit={saveSettings} className="space-y-4">
            <div className="space-y-3">
              {builder.map((setting, index) => {
                const field = fieldFor(setting.fieldId)
                if (!field) return null
                const move = (offset: number) => {
                  const ordered = [...builder]
                  const next = ordered[index + offset]
                  if (!next) return
                  ordered[index] = next
                  ordered[index + offset] = setting
                  setBuilder(ordered)
                }
                return (
                  <fieldset
                    key={setting.fieldId}
                    className="space-y-2 rounded-lg border border-[var(--db-border)] p-3"
                  >
                    <legend className="px-1 text-sm font-medium">{field.name}</legend>
                    <div className="flex flex-wrap gap-1">
                      <button
                        type="button"
                        className={button}
                        aria-label={fill(t.formMoveUp, { name: field.name })}
                        disabled={index === 0}
                        onClick={() => move(-1)}
                      >
                        <ArrowUp size={15} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className={button}
                        aria-label={fill(t.formMoveDown, { name: field.name })}
                        disabled={index === builder.length - 1}
                        onClick={() => move(1)}
                      >
                        <ArrowDown size={15} aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        className={button}
                        disabled={!canOmit(field)}
                        onClick={() =>
                          setBuilder(builder.filter(({ fieldId }) => fieldId !== field.id))
                        }
                      >
                        {t.formHideField}
                      </button>
                    </div>
                    <label className="block text-xs">
                      {t.formLabel}
                      <input
                        className={control}
                        maxLength={120}
                        placeholder={field.name}
                        value={setting.label ?? ''}
                        onChange={(event) => changeBuilder(field.id, { label: event.target.value })}
                      />
                    </label>
                    <label className="block text-xs">
                      {t.formHelp}
                      <input
                        className={control}
                        maxLength={1000}
                        placeholder={field.description}
                        value={setting.help ?? ''}
                        onChange={(event) => changeBuilder(field.id, { help: event.target.value })}
                      />
                    </label>
                    {field.type !== 'attachment' ? (
                      <label className="flex w-fit items-center gap-2 text-sm">
                        <input
                          type="checkbox"
                          checked={Boolean(field.required || setting.required)}
                          disabled={field.required}
                          onChange={(event) =>
                            changeBuilder(field.id, { required: event.target.checked })
                          }
                        />
                        {t.formRequired}
                      </label>
                    ) : null}
                  </fieldset>
                )
              })}
            </div>
            {available.some((field) => !builder.some(({ fieldId }) => fieldId === field.id)) ? (
              <label className="block text-sm">
                {t.formShowField}
                <select
                  className={control}
                  value=""
                  onChange={(event) => {
                    const fieldId = event.target.value
                    if (fieldId) setBuilder([...builder, { fieldId }])
                  }}
                >
                  <option value="">{t.gridBulkEmpty}</option>
                  {available
                    .filter((field) => !builder.some(({ fieldId }) => fieldId === field.id))
                    .map((field) => (
                      <option key={field.id} value={field.id}>
                        {field.name}
                      </option>
                    ))}
                </select>
              </label>
            ) : null}
            <button type="submit" className={button} disabled={busy}>
              {t.save}
            </button>
          </form>
        ) : done ? (
          <div className="space-y-3 py-4">
            <p className="flex items-center gap-2 text-sm font-medium">
              <CheckCircle2 size={18} aria-hidden="true" />
              {t.formSubmitted}
            </p>
            <button
              type="button"
              className={button}
              onClick={() => {
                setDone(false)
                setDraft({})
              }}
            >
              {t.formSubmitAnother}
            </button>
          </div>
        ) : savedFields.length ? (
          <form onSubmit={submit} className="space-y-5">
            {!pending
              ? savedFields.map((setting) => {
                  const field = fieldFor(setting.fieldId)
                  return field ? (
                    <FormField
                      key={field.id}
                      field={field}
                      label={setting.label || field.name}
                      help={setting.help || field.description}
                      required={Boolean(setting.required || field.required)}
                      invalid={invalid.has(field.id)}
                      users={users}
                      value={draft[field.id] ?? initialValue(field)}
                      onChange={(value) =>
                        setDraft((current) => ({ ...current, [field.id]: value }))
                      }
                    />
                  ) : null
                })
              : null}
            <button
              type="submit"
              className={`${button} border-[var(--db-accent)] bg-[var(--db-accent-soft)]`}
              disabled={busy}
            >
              {busy ? t.saving : pending ? t.formRetryUploads : t.formSubmit}
            </button>
          </form>
        ) : (
          <p className="text-sm text-[var(--db-text-muted)]">{t.formNoFields}</p>
        )}
      </div>
    </section>
  )
}
