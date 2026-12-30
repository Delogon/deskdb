import {
  formatClipboardCell,
  type GridColumn,
  type GridUser,
  getSelectOptions,
  inputNumberText,
  numberLocale,
  ownNumberPaste,
  parseClipboardCell,
} from '@deskdb/grid'
import { Flag, Flame, Heart, Star, ThumbsUp, X } from 'lucide-react'
import { lazy, Suspense, useId, useState } from 'react'
import { dateTimeLocal } from '../../lib/calendar'
import { fill, useI18n } from '../../lib/i18n'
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
  const text = formatClipboardCell(value, field)
  return field.type === 'number' ? inputNumberText(text) : text
}

/**
 * A draft as a form condition compares it: the server compares the stored
 * number, so "0,5" is compared as 0.5.
 */
export function conditionValue(field: GridColumn, value: DraftValue): unknown {
  if (field.type !== 'number' || typeof value !== 'string' || !value.trim()) return value
  try {
    return formatClipboardCell(parseClipboardCell(value, field), field)
  } catch {
    return value
  }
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

const ratingIcons = { star: Star, heart: Heart, thumbsUp: ThumbsUp, flag: Flag, flame: Flame }

/** RatingInput is a row of icon buttons, as the grid shows a rating, with a way to clear it. */
function RatingInput({
  field,
  label,
  value,
  describedBy,
  invalid,
  onChange,
}: {
  field: GridColumn
  label: string
  value: string
  describedBy?: string
  invalid?: boolean
  onChange: (value: string) => void
}) {
  const { t } = useI18n()
  const rawMax = typeof field.options?.max === 'number' ? Math.floor(field.options.max) : 5
  const max = Math.max(1, Math.min(20, rawMax))
  const rawIcon = field.options?.icon
  const Icon =
    typeof rawIcon === 'string' && rawIcon in ratingIcons
      ? ratingIcons[rawIcon as keyof typeof ratingIcons]
      : Star
  const parsed = Number.parseInt(value, 10)
  const current = Number.isFinite(parsed) ? parsed : 0
  const size = 'inline-flex size-11 items-center justify-center rounded-md sm:size-8'
  return (
    <fieldset
      aria-label={label}
      aria-describedby={describedBy}
      aria-invalid={invalid}
      className={`m-0 flex min-w-0 flex-wrap items-center gap-0.5 p-0 ${
        invalid ? 'rounded-lg border border-[var(--db-danger)]' : 'border-0'
      }`}
    >
      {Array.from({ length: max }, (_, idx) => idx + 1).map((step) => (
        <button
          key={step}
          type="button"
          aria-pressed={step === current}
          aria-label={fill(t.formRatingOption, { value: step, max })}
          className={`${size} focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
            step <= current ? 'text-[var(--db-warning)]' : 'text-[var(--db-text-muted)]'
          }`}
          onClick={() => onChange(step === current ? '' : String(step))}
        >
          <Icon size={22} fill={step <= current ? 'currentColor' : 'none'} aria-hidden="true" />
        </button>
      ))}
      {current > 0 ? (
        <button
          type="button"
          aria-label={t.formRatingClear}
          className={`${size} text-[var(--db-text-muted)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]`}
          onClick={() => onChange('')}
        >
          <X size={16} aria-hidden="true" />
        </button>
      ) : null}
    </fieldset>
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
  const helpId = help ? `${id}-help` : undefined
  const errorId = `${id}-error`
  const describedBy = [helpId, invalid ? errorId : ''].filter(Boolean).join(' ') || undefined
  const empty = value === '' || value == null || (Array.isArray(value) && value.length === 0)
  const example = new Intl.NumberFormat(numberLocale()).format(1.5)
  const problem = !invalid
    ? null
    : empty
      ? t.formFieldRequired
      : field.type === 'number'
        ? fill(t.formFieldNumber, { example })
        : t.formFieldInvalid
  const message = problem ? (
    <p id={errorId} className="text-xs text-[var(--db-danger)]">
      {problem}
    </p>
  ) : null
  const border = invalid ? ' border-[var(--db-danger)]' : ''
  const box = `${control}${border}`
  const framed = invalid ? ' rounded-lg border border-[var(--db-danger)] p-2' : ''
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
          <p id={helpId} className="text-xs text-[var(--db-text-muted)]">
            {help}
          </p>
        ) : null}
        <div className={`flex flex-wrap gap-2${framed}`}>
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
        {message}
      </fieldset>
    )
  }

  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium">
        {labelText}
      </label>
      {help ? (
        <p id={helpId} className="text-xs text-[var(--db-text-muted)]">
          {help}
        </p>
      ) : null}
      {field.type === 'rating' ? (
        <RatingInput
          field={field}
          label={label}
          value={text}
          describedBy={describedBy}
          invalid={invalid}
          onChange={onChange}
        />
      ) : field.type === 'attachment' ? (
        <input
          id={id}
          type="file"
          multiple
          className={box}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          onChange={(event) => onChange(Array.from(event.currentTarget.files ?? []))}
        />
      ) : field.type === 'checkbox' ? (
        <input
          id={id}
          type="checkbox"
          aria-describedby={describedBy}
          aria-invalid={invalid}
          className="size-5 accent-[var(--db-accent)] aria-invalid:outline-2 aria-invalid:outline-[var(--db-danger)]"
          checked={Boolean(value)}
          onChange={(event) => onChange(event.target.checked)}
        />
      ) : field.type === 'singleSelect' || field.type === 'collaborator' ? (
        <select
          id={id}
          value={text}
          className={box}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        >
          <option value="">{t.formChooseOption}</option>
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
            className={`${box} min-h-20 text-left`}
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
          className={box}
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
          className={box}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
          onPaste={(event) => {
            const next = field.type === 'number' ? ownNumberPaste(event) : null
            if (next === null) return
            event.preventDefault()
            onChange(next)
          }}
        />
      )}
      {message}
    </div>
  )
}

/** conditionLabel renders what a condition means, for the editor and the row. */

/** Moves the focus to the first field of a form that is marked as wrong. */
export function focusFirstInvalid(form: HTMLElement) {
  const marked = form.querySelector<HTMLElement>('[aria-invalid="true"]')
  if (!marked) return
  const control = marked.matches('input, select, textarea, button')
    ? marked
    : marked.querySelector<HTMLElement>('input, select, textarea, button')
  control?.focus()
}
