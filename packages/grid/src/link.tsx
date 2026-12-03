// The link cell: chips that name the linked records, and a picker that
// searches the linked table. The grid keeps no server state, so the app hands
// the picker two functions, search and create, through the cell context.
import { type KeyboardEvent, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { SelectPopover, useOutsideDismiss } from './popover.tsx'
import type {
  CellEditContext,
  FieldCellPlugin,
  GridColumn,
  GridRow,
  LinkEditorLabels,
  LinkFieldOptions,
  LinkRecord,
} from './types.ts'

/** The server keeps at most this many records in one link field of one record. */
export const MAX_LINKS = 1000

export const defaultLinkEditorLabels: LinkEditorLabels = {
  dialog: (column) => `Link records for ${column}`,
  search: 'Search records to link',
  placeholder: 'Search by name…',
  loading: 'Loading…',
  empty: 'No matching records',
  more: 'More records match. Refine the search.',
  failed: 'The records could not be loaded.',
  create: (name) => `Create “${name}”`,
  creating: 'Creating…',
  createFailed: 'The record could not be created.',
  unlink: (name) => `Unlink ${name}`,
  unlinkAll: 'Unlink all',
  done: 'Done',
  add: 'Link records',
  none: 'No records linked yet.',
  claimed: 'Already linked in another record',
  self: 'this record',
  limit: 'A record can link to at most 1000 records in one field.',
}

/** Reads the record ids of a link value. */
export function getLinkIds(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((id): id is string => typeof id === 'string' && id !== '')
    : []
}

/** The link options of a column, typed, from `link` or from the raw options. */
export function getLinkOptions(column: GridColumn): LinkFieldOptions | undefined {
  if (column.link) return column.link
  const raw = column.options
  if (!raw || typeof raw !== 'object') return undefined
  const targetTableId = raw.targetTableId
  if (typeof targetTableId !== 'string' || !targetTableId) return undefined
  return {
    targetTableId,
    relation: raw.relation === 'oneToMany' ? 'oneToMany' : 'manyToMany',
    deleteBehavior: raw.deleteBehavior === 'blockDelete' ? 'blockDelete' : 'clearReference',
    selfLink: raw.selfLink === true,
  }
}

/** A record whose label is not loaded is named by the start of its id. */
export function shortLinkId(id: string): string {
  return id.length > 8 ? `${id.slice(0, 8)}…` : id
}

function LinkGlyph() {
  return (
    <svg
      width={12}
      height={12}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className="shrink-0 opacity-70"
    >
      <path d="M6.5 9.5 9.5 6.5M5 7.5 3.75 8.75a2.5 2.5 0 0 0 3.5 3.5L8.5 11M11 8.5l1.25-1.25a2.5 2.5 0 0 0-3.5-3.5L7.5 5" />
    </svg>
  )
}

function CrossGlyph() {
  return (
    <svg
      width={12}
      height={12}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.6}
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M4 4l8 8M12 4l-8 8" />
    </svg>
  )
}

/** One linked record, with a button that unlinks it when `onRemove` is given. */
function LinkChip({
  label,
  removeLabel,
  onRemove,
  muted = false,
}: {
  label: string
  removeLabel?: string
  onRemove?: () => void
  muted?: boolean
}) {
  return (
    <span
      className={`inline-flex max-w-full shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium ${
        muted
          ? 'bg-[var(--db-surface-muted)] text-[var(--db-text-muted)]'
          : 'bg-[var(--db-accent-soft)] text-[var(--db-text)]'
      }`}
    >
      <LinkGlyph />
      <span className="truncate">{label}</span>
      {onRemove ? (
        <button
          type="button"
          onClick={onRemove}
          aria-label={removeLabel}
          className="-mr-0.5 rounded p-0.5 hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
        >
          <CrossGlyph />
        </button>
      ) : null}
    </span>
  )
}

/** The linked records as chips; each can be unlinked when `onUnlink` is given. */
export function LinkChips({
  selected,
  labelOf,
  labels,
  onUnlink,
  selfId,
  disabled = false,
}: {
  selected: readonly string[]
  labelOf: (recordId: string) => string
  labels: LinkEditorLabels
  onUnlink?: (recordId: string) => void
  /** The record that holds the link; a self-link to it says so. */
  selfId?: string
  disabled?: boolean
}) {
  if (selected.length === 0) return null
  return (
    <div className="flex flex-wrap items-center gap-1">
      {selected.map((id) => {
        const label = labelOf(id)
        const name = id === selfId ? `${label} (${labels.self})` : label
        return (
          <LinkChip
            key={id}
            label={name}
            removeLabel={labels.unlink(name)}
            onRemove={onUnlink && !disabled ? () => onUnlink(id) : undefined}
          />
        )
      })}
    </div>
  )
}

interface LinkPickerProps {
  column: GridColumn
  /** The record that holds the link. Its own claims do not count against it. */
  row: GridRow
  selected: readonly string[]
  /** Adds the record, or removes it when it is already selected. */
  onToggle: (record: LinkRecord) => void
  labels: LinkEditorLabels
  searchLinkRecords?: CellEditContext['searchLinkRecords']
  createLinkRecord?: CellEditContext['createLinkRecord']
  /** The query the search starts with, such as the key that opened the editor. */
  initialQuery?: string
  /** How long to wait after a keystroke before asking for records. */
  debounceMs?: number
  disabled?: boolean
  onEscape: () => void
  /** Hears of every record the picker has seen, so the host can label it. */
  onSeen?: (record: LinkRecord) => void
  /** Reports whether a record is being created, so the host can hold on. */
  onBusyChange?: (busy: boolean) => void
  /** Keeps the search input focused when the picker mounts. */
  autoFocus?: boolean
}

/**
 * Search and choose records to link. The input is a combobox over the list:
 * Arrow keys move, Enter toggles the active record or creates one, Escape
 * leaves. Records claimed elsewhere in a one-to-many link cannot be chosen.
 */
export function LinkPicker({
  column,
  row,
  selected,
  onToggle,
  labels,
  searchLinkRecords,
  createLinkRecord,
  initialQuery = '',
  debounceMs = 200,
  disabled = false,
  onEscape,
  onSeen,
  onBusyChange,
  autoFocus = true,
}: LinkPickerProps) {
  const id = useId()
  const listId = `${id}-list`
  const statusId = `${id}-status`
  const optionId = (index: number) => `${id}-option-${index}`
  const [query, setQuery] = useState(initialQuery)
  const [results, setResults] = useState<LinkRecord[]>([])
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading')
  const [creating, setCreating] = useState(false)
  const [createError, setCreateError] = useState(false)
  const [more, setMore] = useState(false)
  const [active, setActive] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const closedRef = useRef(false)
  const seenRef = useRef(onSeen)
  seenRef.current = onSeen
  const busyRef = useRef(onBusyChange)
  busyRef.current = onBusyChange
  const toggleRef = useRef(onToggle)
  toggleRef.current = onToggle

  useEffect(() => {
    closedRef.current = false
    if (autoFocus) inputRef.current?.focus()
    return () => {
      closedRef.current = true
    }
  }, [autoFocus])

  useEffect(() => {
    if (!searchLinkRecords) {
      setResults([])
      setStatus('ready')
      return
    }
    let cancelled = false
    setStatus('loading')
    const timer = setTimeout(() => {
      searchLinkRecords(column.id, query.trim())
        .then((page) => {
          if (cancelled) return
          setResults(page.records)
          setMore(Boolean(page.more))
          setStatus('ready')
          setActive(0)
          for (const record of page.records) seenRef.current?.(record)
        })
        .catch(() => {
          if (!cancelled) setStatus('error')
        })
    }, debounceMs)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [query, searchLinkRecords, column.id, debounceMs])

  useEffect(() => {
    // jsdom has no scrollIntoView; the browser moves the active option into view.
    if (!results[active]) return
    document.getElementById(`${id}-option-${active}`)?.scrollIntoView?.({ block: 'nearest' })
  }, [active, results, id])

  const trimmed = query.trim()
  const isSelected = (record: LinkRecord) => selected.includes(record.id)
  const isClaimed = (record: LinkRecord) =>
    Boolean(record.claimedBy?.some((sourceId) => sourceId !== row.id))
  const full = selected.length >= MAX_LINKS
  const isDisabled = (record: LinkRecord) => isClaimed(record) || (!isSelected(record) && full)
  const exact = results.find((record) => record.label.toLowerCase() === trimmed.toLowerCase())
  const canCreate = Boolean(createLinkRecord) && trimmed !== '' && !creating && !exact

  const toggle = (record: LinkRecord) => {
    if (disabled || creating || isDisabled(record)) return
    setCreateError(false)
    toggleRef.current(record)
  }

  const create = async () => {
    if (!createLinkRecord || !trimmed || creating || disabled) return
    setCreating(true)
    setCreateError(false)
    busyRef.current?.(true)
    try {
      const created = await createLinkRecord(column.id, trimmed)
      if (closedRef.current) return
      if (!created) {
        setCreateError(true)
        return
      }
      seenRef.current?.(created)
      setResults((previous) => [created, ...previous.filter((record) => record.id !== created.id)])
      setQuery('')
      inputRef.current?.focus()
      toggleRef.current(created)
    } catch {
      if (!closedRef.current) setCreateError(true)
    } finally {
      busyRef.current?.(false)
      if (!closedRef.current) setCreating(false)
    }
  }

  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      event.stopPropagation()
      setActive((previous) => Math.min(Math.max(results.length - 1, 0), previous + 1))
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      event.stopPropagation()
      setActive((previous) => Math.max(0, previous - 1))
    } else if (event.key === 'Home' && results.length) {
      event.preventDefault()
      event.stopPropagation()
      setActive(0)
    } else if (event.key === 'End' && results.length) {
      event.preventDefault()
      event.stopPropagation()
      setActive(results.length - 1)
    } else if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      event.preventDefault()
      event.stopPropagation()
      if (creating || disabled) return
      const target = results[active]
      if (target && !isDisabled(target)) {
        toggle(target)
      } else if (canCreate) {
        void create()
      }
    } else if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      if (!creating) onEscape()
    }
  }

  const loading = status === 'loading'
  const hint =
    status === 'error'
      ? labels.failed
      : loading
        ? labels.loading
        : results.length === 0 && !canCreate
          ? labels.empty
          : more
            ? labels.more
            : ''

  return (
    <div className="space-y-1">
      <input
        ref={inputRef}
        type="text"
        role="combobox"
        aria-expanded="true"
        aria-haspopup="listbox"
        aria-autocomplete="list"
        aria-controls={listId}
        aria-activedescendant={results[active] ? optionId(active) : undefined}
        aria-busy={loading}
        aria-describedby={hint ? statusId : undefined}
        aria-label={labels.search}
        placeholder={labels.placeholder}
        value={query}
        readOnly={creating || disabled}
        onChange={(event) => {
          setQuery(event.target.value)
          setCreateError(false)
        }}
        onKeyDown={onKeyDown}
        className="mb-1 w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs text-[var(--db-text)] outline-none placeholder:text-[var(--db-text-muted)] focus:border-[var(--db-accent)]"
      />
      <div
        id={listId}
        role="listbox"
        aria-multiselectable="true"
        aria-label={labels.dialog(column.name)}
        className="max-h-52 space-y-0.5 overflow-y-auto"
      >
        {results.map((record, index) => {
          const selectedHere = isSelected(record)
          const disabledHere = isDisabled(record)
          const note = isClaimed(record)
            ? labels.claimed
            : record.id === row.id
              ? labels.self
              : undefined
          const noteId = note ? `${optionId(index)}-note` : undefined
          return (
            <div
              key={record.id}
              id={optionId(index)}
              role="option"
              tabIndex={-1}
              aria-selected={selectedHere}
              aria-disabled={disabledHere || undefined}
              aria-label={record.label}
              aria-describedby={noteId}
              onMouseDown={(event) => event.preventDefault()}
              onMouseEnter={() => setActive(index)}
              onClick={() => toggle(record)}
              onKeyDown={(event) => {
                if (event.key === 'Enter' || event.key === ' ') {
                  event.preventDefault()
                  event.stopPropagation()
                  toggle(record)
                }
              }}
              className={`flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-xs ${
                index === active ? 'bg-[var(--db-surface-hover)]' : ''
              } ${disabledHere ? 'text-[var(--db-text-muted)]' : 'text-[var(--db-text)]'}`}
            >
              <span
                aria-hidden="true"
                className={`flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded border text-[10px] leading-none ${
                  selectedHere
                    ? 'border-[var(--db-accent)] bg-[var(--db-accent)] text-[var(--db-accent-text)]'
                    : 'border-[var(--db-border)]'
                }`}
              >
                {selectedHere ? '✓' : ''}
              </span>
              <span className={`min-w-0 flex-1 truncate ${selectedHere ? 'font-medium' : ''}`}>
                {record.label}
              </span>
              {note ? (
                <span id={noteId} className="shrink-0 text-[10px] text-[var(--db-text-muted)]">
                  {note}
                </span>
              ) : null}
            </div>
          )
        })}
      </div>
      {hint ? (
        <p
          id={statusId}
          role={status === 'error' ? 'alert' : 'status'}
          className={`px-2 text-xs ${
            status === 'error' ? 'text-[var(--db-danger)]' : 'text-[var(--db-text-muted)]'
          }`}
        >
          {hint}
        </p>
      ) : null}
      {full ? (
        <p role="status" className="px-2 text-xs text-[var(--db-text-muted)]">
          {labels.limit}
        </p>
      ) : null}
      {canCreate ? (
        <button
          type="button"
          disabled={creating || disabled}
          onClick={() => void create()}
          className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
        >
          <span aria-hidden="true">+</span>
          <span className="truncate">{labels.create(trimmed)}</span>
        </button>
      ) : null}
      {creating ? (
        <p role="status" className="px-2 text-xs text-[var(--db-text-muted)]">
          {labels.creating}
        </p>
      ) : null}
      {createError ? (
        <p role="alert" className="px-2 text-xs text-[var(--db-danger)]">
          {labels.createFailed}
        </p>
      ) : null}
    </div>
  )
}

/** The grid editor: the selected records as chips, the search, and Done. */
export function LinkEditor({
  value,
  initialInput,
  column,
  row,
  searchLinkRecords,
  createLinkRecord,
  linkEditorLabels: labels = defaultLinkEditorLabels,
  commit,
  cancel,
}: CellEditContext) {
  const initialIds = useMemo(() => getLinkIds(value), [value])
  const [selected, setSelected] = useState<string[]>(initialIds)
  const [known, setKnown] = useState<Readonly<Record<string, string>>>({})
  const [busy, setBusy] = useState(false)
  const selectedRef = useRef(selected)
  selectedRef.current = selected
  const containerRef = useRef<HTMLDivElement>(null)
  const closedRef = useRef(false)

  useEffect(() => {
    closedRef.current = false
    return () => {
      closedRef.current = true
    }
  }, [])

  const finishCancel = useCallback(() => {
    if (closedRef.current) return
    closedRef.current = true
    cancel()
  }, [cancel])

  // An unchanged selection is written back as the value that was read, so the
  // grid sees no change and saves nothing.
  const finishCommit = useCallback(
    (next: string[]) => {
      if (closedRef.current) return
      closedRef.current = true
      const unchanged =
        next.length === initialIds.length && next.every((id, index) => id === initialIds[index])
      commit(unchanged ? (value ?? null) : next.length === 0 ? null : next, 'none')
    },
    [commit, initialIds, value],
  )

  const dismiss = () => {
    if (!busy) finishCommit(selectedRef.current)
  }
  useOutsideDismiss(containerRef, dismiss)

  const labelOf = (recordId: string) =>
    known[recordId] ?? column.linkLabels?.[recordId] ?? shortLinkId(recordId)
  const toggle = ({ id }: LinkRecord) =>
    setSelected((previous) =>
      previous.includes(id) ? previous.filter((item) => item !== id) : [...previous, id],
    )
  const selfLink = getLinkOptions(column)?.selfLink === true

  return (
    <SelectPopover
      containerRef={containerRef}
      label={labels.dialog(column.name)}
      busy={busy}
      onDismiss={dismiss}
      width={320}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.preventDefault()
          event.stopPropagation()
          if (!busy) finishCancel()
        }
      }}
    >
      <LinkChips
        selected={selected}
        labelOf={labelOf}
        labels={labels}
        selfId={selfLink ? row.id : undefined}
        onUnlink={(recordId) =>
          setSelected((previous) => previous.filter((item) => item !== recordId))
        }
      />
      <LinkPicker
        column={column}
        row={row}
        selected={selected}
        onToggle={toggle}
        labels={labels}
        searchLinkRecords={searchLinkRecords}
        createLinkRecord={createLinkRecord}
        initialQuery={initialInput}
        onEscape={finishCancel}
        onSeen={(record) =>
          setKnown((previous) =>
            previous[record.id] === record.label
              ? previous
              : { ...previous, [record.id]: record.label },
          )
        }
        onBusyChange={setBusy}
      />
      <div className="mt-1.5 flex items-center justify-end gap-1.5 border-t border-[var(--db-border-subtle)] pt-1.5">
        {selected.length > 0 ? (
          <button
            type="button"
            disabled={busy}
            onClick={() => setSelected([])}
            className="rounded px-2 py-1 text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]"
          >
            {labels.unlinkAll}
          </button>
        ) : null}
        <button
          type="button"
          disabled={busy}
          onClick={() => finishCommit(selected)}
          className="rounded bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
        >
          {labels.done}
        </button>
      </div>
    </SelectPopover>
  )
}

/** The text of one linked record in a cell. */
function linkText(recordId: string, labels: Readonly<Record<string, string>> | undefined): string {
  // While the labels are not loaded at all, the chip waits; a record the
  // loaded labels do not name is shown by its id.
  return labels ? (labels[recordId] ?? shortLinkId(recordId)) : '…'
}

export const linkPlugin: FieldCellPlugin = {
  emptyValue: null,
  render: ({ value, column }) => {
    const ids = getLinkIds(value)
    if (ids.length === 0) return null
    return (
      <div className="flex items-center gap-1 overflow-hidden">
        {ids.map((recordId) => {
          const text = linkText(recordId, column.linkLabels)
          return (
            <span
              key={recordId}
              title={text}
              className="inline-flex shrink-0 items-center gap-1 rounded-md bg-[var(--db-accent-soft)] px-1.5 py-0.5 text-xs font-medium text-[var(--db-text)]"
            >
              <LinkGlyph />
              <span className="truncate">{text}</span>
            </span>
          )
        })}
      </div>
    )
  },
  editor: (ctx) => <LinkEditor {...ctx} />,
}
