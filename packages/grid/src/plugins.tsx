import { CollaboratorEditor } from './editors/CollaboratorEditor.tsx'
import { DateEditor } from './editors/DateEditor.tsx'
import { MultiSelectEditor } from './editors/MultiSelectEditor.tsx'
import { SingleSelectEditor } from './editors/SingleSelectEditor.tsx'
import { LongTextEditor, NumberEditor, TextEditor } from './editors/TextEditors.tsx'
import {
  displayNumberText,
  formatDateTime,
  formatFallbackUserId,
  formatNumberValue,
  getSelectOptions,
  getUserInitials,
  isNumericFormula,
  stripHtmlToPlainText,
  toMailtoHref,
  toSafeHttpUrl,
  toTelHref,
} from './format.ts'
import { linkPlugin } from './link.tsx'
import type { CellRegistry, FieldCellPlugin, GridUser } from './types.ts'

type RatingIconKind = 'star' | 'heart' | 'thumbsUp' | 'flag' | 'flame'

function RatingGlyph({ kind, filled }: { kind: RatingIconKind; filled: boolean }) {
  let path: string
  switch (kind) {
    case 'heart':
      path =
        'M8 13.5s-5.25-3.2-5.25-6.95A3.05 3.05 0 0 1 8 4.42a3.05 3.05 0 0 1 5.25 2.13C13.25 10.3 8 13.5 8 13.5Z'
      break
    case 'thumbsUp':
      path =
        'M5.5 7.25V13.5H3a1 1 0 0 1-1-1V8.25a1 1 0 0 1 1-1h2.5Zm0 0 2.1-4.3A1.2 1.2 0 0 1 9.8 3.5v2.75h2.9a1.25 1.25 0 0 1 1.23 1.48l-.8 4.5a1.25 1.25 0 0 1-1.23 1.02H5.5'
      break
    case 'flag':
      path = 'M3.5 14V2.75m0 .5h7.25l-1.5 2.75 1.5 2.75H3.5'
      break
    case 'flame':
      path =
        'M8.5 2c.25 2.25 3.25 3.75 3.25 6.75a3.75 3.75 0 1 1-7.5 0c0-1.65.85-3.15 2-4.15.1 1.1.8 1.65 1.4 1.65.45 0 .85-.4.85-4.25Z'
      break
    default:
      path =
        'M8 2.1l1.82 3.69 4.08.59-2.95 2.88.7 4.06L8 11.4l-3.65 1.92.7-4.06L2.1 6.38l4.08-.59L8 2.1Z'
      break
  }

  return (
    <svg
      width={15}
      height={15}
      viewBox="0 0 16 16"
      fill={filled ? 'currentColor' : 'none'}
      stroke="currentColor"
      strokeWidth={1.4}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={path} />
    </svg>
  )
}

function UserPill({
  userId,
  users,
  muted = false,
}: {
  userId: unknown
  users?: readonly GridUser[]
  muted?: boolean
}) {
  if (typeof userId !== 'string' || !userId) return null
  const user = users?.find((u) => u.id === userId)
  const label = user ? user.name : formatFallbackUserId(userId)
  const initials = user ? getUserInitials(user.name) : '?'

  return (
    <span
      className={`inline-flex max-w-full items-center gap-1.5 truncate rounded-full px-1.5 py-0.5 text-xs ${
        muted
          ? 'text-[var(--db-text-muted)]'
          : 'bg-[var(--db-surface-muted)] font-medium text-[var(--db-text)]'
      }`}
    >
      <span
        aria-hidden="true"
        className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[9px] font-semibold ${
          muted
            ? 'bg-[var(--db-surface-muted)] text-[var(--db-text-muted)]'
            : 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]'
        }`}
      >
        {initials}
      </span>
      <span className="truncate">{label}</span>
    </span>
  )
}

function gridTextClass(wrapText?: boolean): string {
  return `block text-sm text-[var(--db-text)] ${
    wrapText ? 'self-start overflow-hidden whitespace-pre-wrap wrap-anywhere py-1' : 'truncate'
  }`
}

const textPlugin: FieldCellPlugin = {
  render: ({ value, wrapText }) => (
    <span className={gridTextClass(wrapText)}>{value == null ? '' : String(value)}</span>
  ),
  editor: (ctx) => <TextEditor {...ctx} />,
  emptyValue: null,
}

const longTextPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column, wrapText }) => {
    if (value == null) return null
    const raw = String(value)
    const preview =
      column.options?.richText === true && raw.includes('<') ? stripHtmlToPlainText(raw) : raw
    return <span className={gridTextClass(wrapText)}>{preview}</span>
  },
  editor: (ctx) => <LongTextEditor {...ctx} />,
}

const phonePlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value }) => {
    if (value == null) return null
    const raw = String(value)
    if (!raw.trim()) return null
    const href = toTelHref(raw)
    if (!href) {
      return <span className="block truncate text-sm text-[var(--db-text)]">{raw}</span>
    }
    return (
      <a
        href={href}
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
        className="block truncate text-sm text-[var(--db-accent)] hover:underline"
      >
        {raw}
      </a>
    )
  },
  editor: (ctx) => <TextEditor {...ctx} inputType="tel" inputMode="tel" />,
}

const emailPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value }) => {
    if (value == null) return null
    const raw = String(value)
    if (!raw.trim()) return null
    const href = toMailtoHref(raw)
    if (!href) {
      return <span className="block truncate text-sm text-[var(--db-text)]">{raw}</span>
    }
    return (
      <a
        href={href}
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
        className="block truncate text-sm text-[var(--db-accent)] hover:underline"
      >
        {raw}
      </a>
    )
  },
  editor: (ctx) => <TextEditor {...ctx} inputType="email" inputMode="email" />,
}

const urlPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value }) => {
    if (value == null) return null
    const raw = String(value)
    if (!raw.trim()) return null
    const href = toSafeHttpUrl(raw)
    if (!href) {
      return <span className="block truncate text-sm text-[var(--db-text)]">{raw}</span>
    }
    return (
      <a
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
        className="block truncate text-sm text-[var(--db-accent)] hover:underline"
      >
        {raw}
      </a>
    )
  },
  editor: (ctx) => <TextEditor {...ctx} inputType="url" inputMode="url" />,
}

const ratingPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column, commit }) => {
    const rawMax = typeof column.options?.max === 'number' ? Math.floor(column.options.max) : 5
    const max = Math.max(1, Math.min(20, rawMax))
    const current = typeof value === 'number' && Number.isFinite(value) ? value : 0
    const rawIcon = column.options?.icon
    const kind: RatingIconKind =
      rawIcon === 'heart' ||
      rawIcon === 'thumbsUp' ||
      rawIcon === 'flag' ||
      rawIcon === 'flame' ||
      rawIcon === 'star'
        ? rawIcon
        : 'star'
    const steps = Array.from({ length: max }, (_, idx) => idx + 1)

    return (
      <div className="flex items-center gap-0.5">
        {steps.map((step) => {
          const filled = step <= current
          return (
            <button
              key={step}
              type="button"
              tabIndex={-1}
              disabled={column.readOnly}
              aria-label={`Rate ${step} of ${max}`}
              aria-pressed={step === current}
              onClick={(e) => {
                e.stopPropagation()
                if (!column.readOnly) {
                  commit(step === current ? null : step)
                }
              }}
              onDoubleClick={(e) => e.stopPropagation()}
              className={`rounded p-0.5 transition-colors focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
                column.readOnly ? 'cursor-default' : 'cursor-pointer hover:scale-110'
              } ${
                filled
                  ? 'text-[var(--db-warning)]'
                  : 'text-[var(--db-text-muted)] opacity-45 hover:opacity-80'
              }`}
            >
              <RatingGlyph kind={kind} filled={filled} />
            </button>
          )
        })}
      </div>
    )
  },
}

const collaboratorPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, users }) => <UserPill userId={value} users={users} />,
  editor: (ctx) => <CollaboratorEditor {...ctx} />,
}

// A reference of a time series names one record of another table (M7-D07).
// It is shown by the record's label, read with the link labels, and is set
// by its id: the grid offers no picker for it.
const referencePlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column }) => {
    if (typeof value !== 'string' || !value) return null
    return (
      <span className="block truncate text-sm text-[var(--db-text)]">
        {column.linkLabels?.[value] ?? value.slice(0, 8)}
      </span>
    )
  },
}

const systemUserPlugin: FieldCellPlugin = {
  render: ({ value, users }) => <UserPill userId={value} users={users} muted />,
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
      <span className="inline-flex max-w-full items-center gap-1.5 truncate rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-medium text-[var(--db-text)]">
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
  editor: (ctx) => <MultiSelectEditor {...ctx} />,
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

const formulaPlugin: FieldCellPlugin = {
  render: ({ value, column }) => (
    <span className="block truncate text-sm text-[var(--db-text)]">
      {value == null ? '—' : isNumericFormula(column) ? displayNumberText(value) : String(value)}
    </span>
  ),
}

const lookupPlugin: FieldCellPlugin = {
  render: (ctx) => {
    if (ctx.column.type === 'rollup' && ctx.value == null) return null
    let options = ctx.column.options
    let type = ctx.column.type
    while ((type === 'lookup' || type === 'rollup') && options) {
      if (type === 'rollup') {
        type = ['all', 'any'].includes(String(options.mode))
          ? 'checkbox'
          : options.mode === 'concat'
            ? 'text'
            : 'autoNumber'
        options = undefined
        break
      }
      if (options.mode === 'count') {
        type = 'number'
        options = undefined
        break
      }
      if (options.mode === 'join') {
        type = 'text'
        options = undefined
        break
      }
      type = typeof options.targetType === 'string' ? options.targetType : ''
      options =
        options.targetOptions && typeof options.targetOptions === 'object'
          ? (options.targetOptions as Record<string, unknown>)
          : undefined
    }
    const plugin = defaultCellRegistry[type]
    if (plugin && type !== 'lookup') {
      return plugin.render({
        ...ctx,
        column: { ...ctx.column, type, options, readOnly: true },
        commit: () => {},
      })
    }
    return (
      <span className="block truncate text-sm">
        {ctx.value == null
          ? ''
          : typeof ctx.value === 'object'
            ? JSON.stringify(ctx.value)
            : String(ctx.value)}
      </span>
    )
  },
}

export const defaultCellRegistry: CellRegistry = {
  text: textPlugin,
  longText: longTextPlugin,
  phone: phonePlugin,
  email: emailPlugin,
  url: urlPlugin,
  number: numberPlugin,
  checkbox: checkboxPlugin,
  singleSelect: singleSelectPlugin,
  multiSelect: multiSelectPlugin,
  link: linkPlugin,
  rating: ratingPlugin,
  collaborator: collaboratorPlugin,
  reference: referencePlugin,
  date: datePlugin,
  dateTime: dateTimePlugin,
  autoNumber: autoNumberPlugin,
  formula: formulaPlugin,
  createdTime: systemTimePlugin,
  lastModifiedTime: systemTimePlugin,
  createdBy: systemUserPlugin,
  lastModifiedBy: systemUserPlugin,
  lookup: lookupPlugin,
  rollup: lookupPlugin,
}

export function createCellRegistry(overrides?: CellRegistry): CellRegistry {
  return { ...defaultCellRegistry, ...overrides }
}
