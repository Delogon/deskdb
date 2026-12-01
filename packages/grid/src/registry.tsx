import { useEffect, useRef, useState } from 'react'
import type { CellEditContext, CellRegistry, FieldCellPlugin, SelectOption } from './types.ts'

/** Reads exact NUL-marked numbers (from web/src/lib/api/exact.ts) without losing digits. */
function displayNumberText(value: unknown): string {
  if (typeof value === 'string') {
    return value.charCodeAt(0) === 0 ? value.slice(1) : value
  }
  if (typeof value === 'number') {
    return String(value)
  }
  return ''
}

function getSelectOptions(options?: Record<string, unknown>): SelectOption[] {
  const raw = options?.options
  if (!Array.isArray(raw)) {
    return []
  }
  return raw.filter(
    (item): item is SelectOption =>
      typeof item === 'object' &&
      item !== null &&
      typeof (item as SelectOption).id === 'string' &&
      typeof (item as SelectOption).name === 'string',
  )
}

function TextEditor({ value, initialInput, commit, cancel }: CellEditContext) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : value == null ? '' : String(value),
  )
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const el = inputRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  return (
    <input
      ref={inputRef}
      type="text"
      value={draft}
      aria-label="Edit cell value"
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => commit(draft === '' ? null : draft, 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        } else if (e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          commit(draft === '' ? null : draft, 'down')
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          commit(draft === '' ? null : draft, e.shiftKey ? 'left' : 'right')
        }
      }}
      className="h-full w-full bg-transparent px-2 text-sm text-[var(--db-text)] outline-none"
    />
  )
}

function NumberEditor({ value, initialInput, commit, cancel }: CellEditContext) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : displayNumberText(value),
  )
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const el = inputRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  const parseDraft = (raw: string): unknown => {
    const trimmed = raw.trim()
    if (trimmed === '') return null
    const parsed = Number(trimmed)
    if (!Number.isFinite(parsed)) return trimmed
    // Preserve exact digits when JS float cannot represent the value losslessly.
    if (String(parsed) !== trimmed && /^-?(?:0|[1-9]\d*)(?:\.\d+)?$/.test(trimmed)) {
      return `\u0000${trimmed}`
    }
    return parsed
  }

  return (
    <input
      ref={inputRef}
      type="text"
      inputMode="decimal"
      value={draft}
      aria-label="Edit number value"
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => commit(parseDraft(draft), 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        } else if (e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          commit(parseDraft(draft), 'down')
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          commit(parseDraft(draft), e.shiftKey ? 'left' : 'right')
        }
      }}
      className="h-full w-full bg-transparent px-2 text-right font-mono text-sm tabular-nums text-[var(--db-text)] outline-none"
    />
  )
}

function SingleSelectEditor({ value, column, commit, cancel }: CellEditContext) {
  const options = getSelectOptions(column.options)
  const current = typeof value === 'string' ? value : ''
  const selectRef = useRef<HTMLSelectElement>(null)

  useEffect(() => {
    selectRef.current?.focus()
  }, [])

  return (
    <select
      ref={selectRef}
      value={current}
      aria-label={`Select ${column.name}`}
      onChange={(e) => commit(e.target.value === '' ? null : e.target.value, 'none')}
      onBlur={() => cancel()}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        }
      }}
      className="h-full w-full bg-[var(--db-surface)] px-2 text-sm text-[var(--db-text)] outline-none"
    >
      <option value="">—</option>
      {options.map((opt) => (
        <option key={opt.id} value={opt.id}>
          {opt.name}
        </option>
      ))}
    </select>
  )
}

function DateEditor({ value, column, commit, cancel }: CellEditContext) {
  const isDateTime = column.type === 'dateTime'
  const toLocal = (raw: unknown): string => {
    if (typeof raw !== 'string' || !raw) return ''
    if (!isDateTime) return raw.slice(0, 10)
    const date = new Date(raw)
    if (Number.isNaN(date.getTime())) return ''
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
  }
  const [draft, setDraft] = useState(() => toLocal(value))
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  const serialize = (raw: string): string | null => {
    if (!raw) return null
    if (!isDateTime) return raw
    const date = new Date(raw)
    return Number.isNaN(date.getTime()) ? null : date.toISOString()
  }

  return (
    <input
      ref={inputRef}
      type={isDateTime ? 'datetime-local' : 'date'}
      value={draft}
      aria-label={`Edit ${column.name}`}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => commit(serialize(draft), 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        } else if (e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          commit(serialize(draft), 'down')
        }
      }}
      className="h-full w-full bg-transparent px-2 text-sm text-[var(--db-text)] outline-none"
    />
  )
}

function formatNumberValue(value: unknown, options?: Record<string, unknown>): string {
  const text = displayNumberText(value)
  if (!text) return ''
  const format = typeof options?.format === 'string' ? options.format : 'integer'
  const currency = typeof options?.currency === 'string' ? options.currency : undefined
  // Keep large/high-precision numbers exact rather than passing through Intl float formatting.
  if (typeof value === 'string' && value.charCodeAt(0) === 0) {
    if (format === 'percent') return `${text}%`
    if (format === 'currency' && currency) return `${currency} ${text}`
    return text
  }
  const num = Number(text)
  if (!Number.isFinite(num)) return text
  const precision = typeof options?.precision === 'number' ? options.precision : 0
  try {
    if (format === 'currency' && currency) {
      return new Intl.NumberFormat(undefined, {
        style: 'currency',
        currency,
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)
    }
    if (format === 'percent') {
      return `${new Intl.NumberFormat(undefined, {
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)}%`
    }
    if (format === 'decimal') {
      return new Intl.NumberFormat(undefined, {
        minimumFractionDigits: precision,
        maximumFractionDigits: precision,
      }).format(num)
    }
    return new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 }).format(num)
  } catch {
    return text
  }
}

function formatDateTime(value: unknown, includeTime: boolean): string {
  if (typeof value !== 'string' || !value) return ''
  if (!includeTime) return value
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return value
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(parsed)
}

const textPlugin: FieldCellPlugin = {
  render: ({ value }) => (
    <span className="block truncate text-sm text-[var(--db-text)]">
      {value == null ? '' : String(value)}
    </span>
  ),
  editor: (ctx) => <TextEditor {...ctx} />,
  emptyValue: null,
}

const numberPlugin: FieldCellPlugin = {
  align: 'right',
  render: ({ value, column }) => (
    <span className="block w-full truncate text-right font-mono text-sm tabular-nums text-[var(--db-text)]">
      {formatNumberValue(value, column.options)}
    </span>
  ),
  editor: (ctx) => <NumberEditor {...ctx} />,
  emptyValue: null,
}

const checkboxPlugin: FieldCellPlugin = {
  align: 'center',
  emptyValue: false,
  render: ({ value, column, commit }) => (
    <input
      type="checkbox"
      checked={Boolean(value)}
      disabled={column.readOnly}
      aria-label={column.name}
      tabIndex={-1}
      onChange={(e) => commit(e.target.checked)}
      onClick={(e) => e.stopPropagation()}
      className="h-4 w-4 cursor-pointer rounded accent-[var(--db-accent)]"
    />
  ),
}

const singleSelectPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column }) => {
    if (typeof value !== 'string' || !value) return null
    const option = getSelectOptions(column.options).find((o) => o.id === value)
    if (!option) return null
    return (
      <span className="inline-flex max-w-full items-center gap-1.5 truncate rounded-full px-2 py-0.5 text-xs font-medium text-[var(--db-text)] bg-[var(--db-surface-muted)]">
        {option.color ? (
          <span
            aria-hidden="true"
            className="h-2 w-2 shrink-0 rounded-full"
            style={{ backgroundColor: option.color }}
          />
        ) : null}
        <span className="truncate">{option.name}</span>
      </span>
    )
  },
  editor: (ctx) => <SingleSelectEditor {...ctx} />,
}

const multiSelectPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column }) => {
    if (!Array.isArray(value) || value.length === 0) return null
    const map = new Map(getSelectOptions(column.options).map((o) => [o.id, o]))
    return (
      <div className="flex items-center gap-1 overflow-hidden">
        {value.map((id) => {
          if (typeof id !== 'string') return null
          const option = map.get(id)
          if (!option) return null
          return (
            <span
              key={option.id}
              className="inline-flex shrink-0 items-center gap-1 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-medium text-[var(--db-text)]"
            >
              {option.color ? (
                <span
                  aria-hidden="true"
                  className="h-1.5 w-1.5 rounded-full"
                  style={{ backgroundColor: option.color }}
                />
              ) : null}
              {option.name}
            </span>
          )
        })}
      </div>
    )
  },
}

const datePlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value }) => (
    <span className="block truncate font-mono text-sm tabular-nums text-[var(--db-text)]">
      {formatDateTime(value, false)}
    </span>
  ),
  editor: (ctx) => <DateEditor {...ctx} />,
}

const dateTimePlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value }) => (
    <span className="block truncate text-sm tabular-nums text-[var(--db-text)]">
      {formatDateTime(value, true)}
    </span>
  ),
  editor: (ctx) => <DateEditor {...ctx} />,
}

const systemTimePlugin: FieldCellPlugin = {
  render: ({ value }) => (
    <span className="block truncate text-xs tabular-nums text-[var(--db-text-muted)]">
      {formatDateTime(value, true)}
    </span>
  ),
}

const autoNumberPlugin: FieldCellPlugin = {
  align: 'right',
  render: ({ value }) => (
    <span className="block w-full truncate text-right font-mono text-xs tabular-nums text-[var(--db-text-muted)]">
      {displayNumberText(value)}
    </span>
  ),
}

export const defaultCellRegistry: CellRegistry = {
  text: textPlugin,
  longText: textPlugin,
  email: textPlugin,
  url: textPlugin,
  number: numberPlugin,
  checkbox: checkboxPlugin,
  singleSelect: singleSelectPlugin,
  multiSelect: multiSelectPlugin,
  date: datePlugin,
  dateTime: dateTimePlugin,
  autoNumber: autoNumberPlugin,
  createdTime: systemTimePlugin,
  lastModifiedTime: systemTimePlugin,
}

export function createCellRegistry(overrides?: CellRegistry): CellRegistry {
  return { ...defaultCellRegistry, ...overrides }
}
