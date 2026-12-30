import { inputNumberText, parseClipboardCell } from '@deskdb/grid'
import { numberToText } from '../../lib/api/exact'
import type { Messages } from '../../lib/i18n'
import { inputClassName } from './types'

/**
 * A default value in the dialog is text (or, for several choices, a list of
 * option ids). Each type reads a saved default into that and writes it back.
 */

function toDateTimeLocal(raw: unknown): string {
  if (typeof raw !== 'string' || !raw) return ''
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

/** The text a saved default shows as. */
export function formatDefault(type: string, value: unknown): string {
  if (value === undefined || value === null) return ''
  switch (type) {
    case 'number':
      return typeof value === 'number' || typeof value === 'string'
        ? inputNumberText(numberToText(value))
        : ''
    case 'checkbox':
      return typeof value === 'boolean' ? (value ? 'true' : 'false') : ''
    case 'rating':
      return typeof value === 'number' && Number.isFinite(value) ? String(Math.floor(value)) : ''
    case 'date':
      return typeof value === 'string' ? value.slice(0, 10) : ''
    case 'dateTime':
      return toDateTimeLocal(value)
    default:
      return typeof value === 'string' ? value : ''
  }
}

/** The option ids of a saved default for several choices. */
export function formatMultiDefault(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value.filter((item): item is string => typeof item === 'string' && item.length > 0)
}

export function hasDefault(value: unknown): boolean {
  if (value === undefined || value === null) return false
  if (Array.isArray(value)) return value.length > 0
  if (typeof value === 'string') return value.length > 0
  return true
}

export type ParsedDefault =
  { ok: true; value?: unknown; empty?: boolean } | { ok: false; error: string }

/** The default to save from what the dialog holds; `empty` when there is none to save. */
export function parseDefault(
  type: string,
  input: string,
  multi: readonly string[],
  limits: { ratingMax: number },
  t: Messages,
): ParsedDefault {
  if (type === 'multiSelect')
    return multi.length ? { ok: true, value: [...multi] } : { ok: true, empty: true }
  const text = input.trim()
  if (!text) return { ok: true, empty: true }
  switch (type) {
    case 'number':
      try {
        const number = parseClipboardCell(text, { id: 'default', name: '', type: 'number' })
        return { ok: true, value: number }
      } catch {
        return { ok: false, error: t.fieldModalInvalidNumberDefault }
      }
    case 'checkbox':
      return text === 'true' || text === 'false'
        ? { ok: true, value: text === 'true' }
        : { ok: true, empty: true }
    case 'rating': {
      const parsed = Number(text)
      return Number.isInteger(parsed) && parsed >= 1 && parsed <= limits.ratingMax
        ? { ok: true, value: parsed }
        : { ok: true, empty: true }
    }
    case 'dateTime': {
      const date = new Date(text)
      return Number.isNaN(date.getTime())
        ? { ok: true, empty: true }
        : { ok: true, value: date.toISOString() }
    }
    default:
      return { ok: true, value: text }
  }
}

const INPUT_TYPES: Record<string, string> = {
  date: 'date',
  dateTime: 'datetime-local',
  email: 'email',
  url: 'url',
  phone: 'tel',
}

/** The input of a default value, in the shape its type takes. */
export function DefaultValueInput({
  id,
  type,
  value,
  onChange,
  t,
  ratingMax,
  options,
  hasUnsavedOptions,
  users,
}: {
  id: string
  type: string
  value: string
  onChange: (value: string) => void
  t: Messages
  ratingMax: number
  /** The saved options of a single choice. */
  options: readonly { id: string; name: string }[]
  /** The single choice has options, but none is saved yet, so none can be the default. */
  hasUnsavedOptions: boolean
  users: readonly { id: string; name: string }[]
}) {
  // The types that choose from a short list.
  const choices: { value: string; label: string }[] | undefined =
    type === 'checkbox'
      ? [
          { value: 'true', label: t.fieldModalTrueOption },
          { value: 'false', label: t.fieldModalFalseOption },
        ]
      : type === 'rating'
        ? Array.from({ length: ratingMax }, (_, idx) => ({
            value: String(idx + 1),
            label: String(idx + 1),
          }))
        : type === 'singleSelect'
          ? options.map((opt) => ({ value: opt.id, label: opt.name }))
          : type === 'collaborator'
            ? [
                ...users.map((u) => ({ value: u.id, label: u.name })),
                ...(value && !users.some((u) => u.id === value) ? [{ value, label: value }] : []),
              ]
            : undefined

  if (!choices) {
    return (
      <input
        id={id}
        type={type === 'number' ? 'text' : (INPUT_TYPES[type] ?? 'text')}
        inputMode={type === 'number' ? 'decimal' : undefined}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className={inputClassName}
      />
    )
  }
  return (
    <div className="space-y-1">
      <select
        id={id}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className={inputClassName}
      >
        <option value="">{t.fieldModalNoneOption}</option>
        {choices.map((choice) => (
          <option key={choice.value} value={choice.value}>
            {choice.label}
          </option>
        ))}
      </select>
      {type === 'singleSelect' && hasUnsavedOptions ? (
        <p className="text-[11px] text-[var(--db-text-muted)]">{t.fieldModalSavedOptionsHint}</p>
      ) : null}
    </div>
  )
}

/** The default of several choices: a checkbox for each saved option. */
export function MultiDefaultInput({
  value,
  onChange,
  options,
  t,
}: {
  value: readonly string[]
  onChange: (value: string[]) => void
  options: readonly { id: string; name: string }[]
  t: Messages
}) {
  return (
    <fieldset className="space-y-1.5">
      <legend className="mb-1 block text-xs font-medium">{t.fieldModalDefaultValue}</legend>
      {options.length > 0 ? (
        <div className="flex flex-wrap gap-2">
          {options.map((opt) => (
            <label
              key={opt.id}
              className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs text-[var(--db-text)]"
            >
              <input
                type="checkbox"
                checked={value.includes(opt.id)}
                onChange={(e) =>
                  onChange(
                    e.target.checked ? [...value, opt.id] : value.filter((id) => id !== opt.id),
                  )
                }
                className="h-3.5 w-3.5 rounded accent-[var(--db-accent)]"
              />
              <span>{opt.name}</span>
            </label>
          ))}
        </div>
      ) : (
        <p className="text-[11px] text-[var(--db-text-muted)]">{t.fieldModalSavedOptionsHint}</p>
      )}
    </fieldset>
  )
}
