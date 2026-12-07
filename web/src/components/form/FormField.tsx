import {
  formatClipboardCell,
  type GridColumn,
  type GridUser,
  getSelectOptions,
  parseClipboardCell,
} from '@deskdb/grid'
import { lazy, Suspense, useId, useState } from 'react'
import { dateTimeLocal } from '../../lib/calendar'
import { useI18n } from '../../lib/i18n'
import { control } from './styles'

const RichTextEditor = lazy(() =>
  import('../RichTextEditor').then((module) => ({ default: module.RichTextEditor })),
)
export type DraftValue = string | boolean | string[] | File[]
export type Draft = Record<string, DraftValue>
export interface FormFieldProps {
  field: GridColumn
  label: string
  help?: string
  required: boolean
  invalid?: boolean
  value?: DraftValue
  users?: readonly GridUser[]
  onChange: (value: DraftValue) => void
}

export function initialValue(field: GridColumn): DraftValue {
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

export function writeValue(
  field: GridColumn,
  value: DraftValue,
  users?: readonly GridUser[],
): unknown {
  if (typeof value !== 'string') return value
  if (field.type === 'singleSelect' || field.type === 'collaborator') return value || null
  return parseClipboardCell(
    field.type === 'dateTime' && value ? new Date(value).toISOString() : value,
    field,
    users,
  )
}

export function FormField({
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

/** conditionLabel renders what a condition means, for the editor and the row. */
