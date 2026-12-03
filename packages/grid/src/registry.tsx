import {
  type HTMLAttributes,
  type HTMLInputTypeAttribute,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'
import type {
  CellEditContext,
  CellRegistry,
  FieldCellPlugin,
  GridUser,
  SelectEditorLabels,
  SelectOption,
} from './types.ts'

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

export function getSelectOptions(options: unknown): SelectOption[] {
  const raw =
    options && typeof options === 'object' && 'options' in options ? options.options : null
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

const HTML_ENTITIES: Record<string, string> = {
  '&amp;': '&',
  '&lt;': '<',
  '&gt;': '>',
  '&quot;': '"',
  '&#39;': "'",
  '&apos;': "'",
  '&nbsp;': ' ',
}

/** Strips HTML tags and basic entities without touching innerHTML. */
function stripHtmlToPlainText(html: string): string {
  return html
    .replace(/<\s*(?:br|\/p|\/div|\/li|\/h[1-6]|\/tr)\b[^>]*>/gi, ' ')
    .replace(/<[^>]+>/g, '')
    .replace(/&(?:amp|lt|gt|quot|#39|apos|nbsp);/gi, (match) => {
      return HTML_ENTITIES[match.toLowerCase()] ?? match
    })
    .replace(/\s+/g, ' ')
    .trim()
}

function toSafeHttpUrl(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.href
    }
    return null
  } catch {
    return null
  }
}

function toTelHref(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  const sanitized = trimmed.replace(/[^\d+*#,;]/g, '')
  return /\d/.test(sanitized) ? `tel:${sanitized}` : null
}

function toMailtoHref(raw: string): string | null {
  const trimmed = raw.trim()
  if (!trimmed || !/^[^\s<>@]+@[^\s<>@]+$/.test(trimmed)) return null
  return `mailto:${trimmed}`
}

function getUserInitials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return '?'
  const first = parts[0]
  if (!first) return '?'
  if (parts.length === 1) return first.slice(0, 2).toUpperCase()
  const last = parts[parts.length - 1]
  return `${first[0] ?? ''}${last?.[0] ?? ''}`.toUpperCase() || '?'
}

function formatFallbackUserId(userId: string): string {
  return userId.length > 12 ? `${userId.slice(0, 8)}…` : userId
}

function useOutsideDismiss(ref: RefObject<HTMLElement | null>, onDismiss: () => void) {
  const onDismissRef = useRef(onDismiss)
  onDismissRef.current = onDismiss

  useEffect(() => {
    const handleOutside = (event: PointerEvent | MouseEvent) => {
      const el = ref.current
      if (!el || !(event.target instanceof Node) || el.contains(event.target)) return
      onDismissRef.current()
    }
    document.addEventListener('pointerdown', handleOutside)
    document.addEventListener('mousedown', handleOutside)
    return () => {
      document.removeEventListener('pointerdown', handleOutside)
      document.removeEventListener('mousedown', handleOutside)
    }
  }, [ref])
}

function TextEditor({
  value,
  initialInput,
  commit,
  cancel,
  inputType = 'text',
  inputMode,
}: CellEditContext & {
  inputType?: HTMLInputTypeAttribute
  inputMode?: HTMLAttributes<HTMLInputElement>['inputMode']
}) {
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
      type={inputType}
      inputMode={inputMode}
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

function LongTextEditor({ value, initialInput, column, commit, cancel }: CellEditContext) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : value == null ? '' : String(value),
  )
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const closedRef = useRef(false)

  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  return (
    <textarea
      ref={textareaRef}
      rows={4}
      value={draft}
      aria-label={`Edit ${column.name}`}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => {
        if (closedRef.current) return
        closedRef.current = true
        commit(draft === '' ? null : draft, 'none')
      }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          if (closedRef.current) return
          closedRef.current = true
          cancel()
        } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
          e.preventDefault()
          e.stopPropagation()
          if (closedRef.current) return
          closedRef.current = true
          commit(draft === '' ? null : draft, 'none')
        } else if (e.key === 'Enter') {
          e.stopPropagation()
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          if (closedRef.current) return
          closedRef.current = true
          commit(draft === '' ? null : draft, e.shiftKey ? 'left' : 'right')
        }
      }}
      className="absolute left-0 top-0 z-30 min-w-[260px] w-full resize-y overflow-auto rounded-md border border-[var(--db-accent)] bg-[var(--db-surface-elevated)] p-2 text-sm text-[var(--db-text)] shadow-lg outline-none"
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

const defaultSelectLabels: SelectEditorLabels = {
  select: (column) => `Select ${column}`,
  filter: (column) => `Filter ${column}`,
  find: 'Find an option…',
  findOrCreate: 'Find or create option…',
  clear: 'Clear',
  empty: 'No options',
  done: 'Done',
  create: (name) => `Create “${name}”`,
  createFailed: 'The option could not be created.',
}

function SelectPopover({
  children,
  containerRef,
  label,
  busy,
  onDismiss,
  onKeyDown,
}: {
  children: ReactNode
  containerRef: RefObject<HTMLDivElement | null>
  label: string
  busy: boolean
  onDismiss: () => void
  onKeyDown: (event: KeyboardEvent<HTMLDivElement>) => void
}) {
  const anchorRef = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const cell = anchorRef.current?.parentElement
    const popup = containerRef.current
    if (!cell || !popup) return
    const position = () => {
      const rect = cell.getBoundingClientRect()
      const width = Math.min(240, window.innerWidth - 16)
      const below = window.innerHeight - rect.bottom - 8
      const above = rect.top - 8
      const opensAbove = below < popup.scrollHeight && above > below
      popup.style.width = `${width}px`
      popup.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - width - 8))}px`
      popup.style.maxHeight = `${Math.max(48, opensAbove ? above : below)}px`
      popup.style.top = `${opensAbove ? rect.top - popup.offsetHeight - 2 : rect.bottom + 2}px`
    }
    position()
    window.addEventListener('resize', position)
    window.addEventListener('scroll', position, true)
    const observer =
      typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(position)
    observer?.observe(popup)
    return () => {
      observer?.disconnect()
      window.removeEventListener('resize', position)
      window.removeEventListener('scroll', position, true)
    }
  }, [containerRef])

  return (
    <>
      <span ref={anchorRef} hidden />
      {createPortal(
        <div
          ref={containerRef}
          role="dialog"
          aria-label={label}
          aria-busy={busy}
          onBlur={(e) => {
            if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) onDismiss()
          }}
          onKeyDown={onKeyDown}
          className="fixed z-40 overflow-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1.5 shadow-lg outline-none"
        >
          {children}
        </div>,
        document.body,
      )}
    </>
  )
}

function SingleSelectEditor({
  value,
  initialInput,
  column,
  onCreateSelectOption,
  selectEditorLabels: labels = defaultSelectLabels,
  commit,
  cancel,
}: CellEditContext) {
  const options = getSelectOptions(column.options)
  const current = typeof value === 'string' ? value : ''
  const [query, setQuery] = useState(() => initialInput ?? '')
  const [creating, setCreating] = useState(false)
  const [createError, setCreateError] = useState(false)
  const containerRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const closedRef = useRef(false)

  useEffect(() => {
    closedRef.current = false
    searchRef.current?.focus()
    return () => {
      closedRef.current = true
    }
  }, [])

  const finishCancel = useCallback(() => {
    if (closedRef.current) return
    closedRef.current = true
    cancel()
  }, [cancel])

  const finishCommit = useCallback(
    (next: string | null) => {
      if (closedRef.current) return
      closedRef.current = true
      commit(next, 'none')
    },
    [commit],
  )

  const dismiss = () => {
    if (!creating) finishCancel()
  }
  useOutsideDismiss(containerRef, dismiss)

  const trimmed = query.trim()
  const lowered = trimmed.toLowerCase()
  const filtered = lowered
    ? options.filter((opt) => opt.name.toLowerCase().includes(lowered))
    : options
  const exactMatch = filtered.find((opt) => opt.name.toLowerCase() === lowered)
  const canCreate = Boolean(
    onCreateSelectOption && trimmed !== '' && Array.from(trimmed).length <= 100 && !exactMatch,
  )

  const handleQuickCreate = async () => {
    if (!onCreateSelectOption || !trimmed || creating) return
    setCreating(true)
    setCreateError(false)
    try {
      const created = await onCreateSelectOption(column.id, trimmed)
      if (created) finishCommit(created.id)
      else setCreateError(true)
    } catch {
      setCreateError(true)
    } finally {
      setCreating(false)
    }
  }

  return (
    <SelectPopover
      containerRef={containerRef}
      label={labels.select(column.name)}
      busy={creating}
      onDismiss={dismiss}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          finishCancel()
        }
      }}
    >
      <input
        ref={searchRef}
        type="text"
        value={query}
        readOnly={creating}
        placeholder={onCreateSelectOption ? labels.findOrCreate : labels.find}
        aria-label={labels.filter(column.name)}
        onChange={(e) => {
          setQuery(e.target.value)
          setCreateError(false)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            e.stopPropagation()
            if (creating) return
            const match = exactMatch ?? filtered[0]
            if (match) {
              finishCommit(match.id)
            } else if (canCreate) {
              void handleQuickCreate()
            }
          }
        }}
        className="mb-1.5 w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs text-[var(--db-text)] outline-none focus:border-[var(--db-accent)]"
      />
      {createError && (
        <p role="alert" className="px-2 text-xs text-[var(--db-danger)]">
          {labels.createFailed}
        </p>
      )}
      <div className="max-h-52 space-y-0.5 overflow-y-auto">
        {current ? (
          <button
            type="button"
            disabled={creating}
            onClick={() => finishCommit(null)}
            className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]"
          >
            <span>{labels.clear}</span>
          </button>
        ) : null}
        {filtered.map((opt) => (
          <button
            key={opt.id}
            type="button"
            disabled={creating}
            onClick={() => finishCommit(opt.id)}
            className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] ${
              opt.id === current ? 'bg-[var(--db-accent-soft)] font-medium' : ''
            }`}
          >
            {opt.color ? (
              <span
                aria-hidden="true"
                className="h-2 w-2 shrink-0 rounded-full"
                style={{ backgroundColor: opt.color }}
              />
            ) : null}
            <span className="truncate">{opt.name}</span>
          </button>
        ))}
        {filtered.length === 0 && !canCreate ? (
          <p className="px-2 py-2 text-xs text-[var(--db-text-muted)]">{labels.empty}</p>
        ) : null}
        {canCreate ? (
          <button
            type="button"
            disabled={creating}
            onClick={() => void handleQuickCreate()}
            className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] disabled:opacity-60"
          >
            <span>+ {labels.create(trimmed)}</span>
          </button>
        ) : null}
      </div>
    </SelectPopover>
  )
}

function MultiSelectEditor({
  value,
  initialInput,
  column,
  onCreateSelectOption,
  selectEditorLabels: labels = defaultSelectLabels,
  commit,
  cancel,
}: CellEditContext) {
  const options = getSelectOptions(column.options)
  const initialIds = useMemo(
    () => (Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : []),
    [value],
  )
  const [selected, setSelected] = useState<string[]>(initialIds)
  const [query, setQuery] = useState(() => initialInput ?? '')
  const [localCreated, setLocalCreated] = useState<SelectOption[]>([])
  const [creating, setCreating] = useState(false)
  const [createError, setCreateError] = useState(false)
  const selectedRef = useRef<string[]>(selected)
  selectedRef.current = selected

  const containerRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const closedRef = useRef(false)

  useEffect(() => {
    closedRef.current = false
    searchRef.current?.focus()
    return () => {
      closedRef.current = true
    }
  }, [])

  const allOptions = useMemo(() => {
    const seen = new Set(options.map((o) => o.id))
    return [...options, ...localCreated.filter((o) => !seen.has(o.id))]
  }, [options, localCreated])

  const commitSelection = useCallback(
    (nextIds: string[]) => {
      if (closedRef.current) return
      closedRef.current = true
      const unchanged =
        nextIds.length === initialIds.length && nextIds.every((id, idx) => id === initialIds[idx])
      if (unchanged) {
        commit(value ?? null, 'none')
      } else {
        commit(nextIds.length === 0 ? null : nextIds, 'none')
      }
    },
    [commit, initialIds, value],
  )

  const dismiss = () => {
    if (!creating) commitSelection(selectedRef.current)
  }
  useOutsideDismiss(containerRef, dismiss)

  const toggleOption = (id: string) => {
    setSelected((prev) => (prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id]))
  }

  const trimmed = query.trim()
  const lowered = trimmed.toLowerCase()
  const filtered = lowered
    ? allOptions.filter((opt) => opt.name.toLowerCase().includes(lowered))
    : allOptions
  const exactMatch = filtered.find((opt) => opt.name.toLowerCase() === lowered)
  const canCreate = Boolean(
    onCreateSelectOption && trimmed !== '' && Array.from(trimmed).length <= 100 && !exactMatch,
  )

  const handleQuickCreate = async () => {
    if (!onCreateSelectOption || !trimmed || creating) return
    setCreating(true)
    setCreateError(false)
    try {
      const created = await onCreateSelectOption(column.id, trimmed)
      if (closedRef.current) return
      if (created) {
        setLocalCreated((prev) => [...prev, created])
        setSelected((prev) => (prev.includes(created.id) ? prev : [...prev, created.id]))
        setQuery('')
        searchRef.current?.focus()
      } else {
        setCreateError(true)
      }
    } catch {
      setCreateError(true)
    } finally {
      setCreating(false)
    }
  }

  return (
    <SelectPopover
      containerRef={containerRef}
      label={labels.select(column.name)}
      busy={creating}
      onDismiss={dismiss}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          if (closedRef.current) return
          closedRef.current = true
          cancel()
        }
      }}
    >
      <input
        ref={searchRef}
        type="text"
        value={query}
        readOnly={creating}
        placeholder={onCreateSelectOption ? labels.findOrCreate : labels.find}
        aria-label={labels.filter(column.name)}
        onChange={(e) => {
          setQuery(e.target.value)
          setCreateError(false)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            e.stopPropagation()
            if (creating) return
            if (exactMatch) {
              toggleOption(exactMatch.id)
            } else if (canCreate) {
              void handleQuickCreate()
            } else if (filtered.length === 1 && filtered[0]) {
              toggleOption(filtered[0].id)
            }
          }
        }}
        className="mb-1.5 w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs text-[var(--db-text)] outline-none focus:border-[var(--db-accent)]"
      />
      {createError && (
        <p role="alert" className="px-2 text-xs text-[var(--db-danger)]">
          {labels.createFailed}
        </p>
      )}
      {filtered.length === 0 && !canCreate ? (
        <p className="px-2 py-2 text-xs text-[var(--db-text-muted)]">{labels.empty}</p>
      ) : (
        <div className="max-h-52 space-y-0.5 overflow-y-auto">
          {filtered.map((opt) => {
            const checked = selected.includes(opt.id)
            return (
              <label
                key={opt.id}
                className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-xs text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]"
              >
                <input
                  type="checkbox"
                  checked={checked}
                  disabled={creating}
                  onChange={() => toggleOption(opt.id)}
                  className="h-3.5 w-3.5 shrink-0 rounded accent-[var(--db-accent)]"
                />
                {opt.color ? (
                  <span
                    aria-hidden="true"
                    className="h-2 w-2 shrink-0 rounded-full"
                    style={{ backgroundColor: opt.color }}
                  />
                ) : null}
                <span className="truncate">{opt.name}</span>
              </label>
            )
          })}
          {canCreate ? (
            <button
              type="button"
              disabled={creating}
              onClick={() => void handleQuickCreate()}
              className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] disabled:opacity-60"
            >
              <span>+ {labels.create(trimmed)}</span>
            </button>
          ) : null}
        </div>
      )}
      <div className="mt-1.5 flex items-center justify-end gap-1.5 border-t border-[var(--db-border-subtle)] pt-1.5">
        {selected.length > 0 ? (
          <button
            type="button"
            disabled={creating}
            onClick={() => setSelected([])}
            className="rounded px-2 py-1 text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]"
          >
            {labels.clear}
          </button>
        ) : null}
        <button
          type="button"
          disabled={creating}
          onClick={() => commitSelection(selected)}
          className="rounded bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)]"
        >
          {labels.done}
        </button>
      </div>
    </SelectPopover>
  )
}

function CollaboratorEditor({
  value,
  initialInput,
  column,
  users = [],
  commit,
  cancel,
}: CellEditContext) {
  const currentId = typeof value === 'string' ? value : ''
  const [query, setQuery] = useState(() => initialInput ?? '')
  const [activeIndex, setActiveIndex] = useState(0)
  const containerRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const closedRef = useRef(false)

  useEffect(() => {
    const el = searchRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    }
  }, [initialInput])

  const filteredUsers = useMemo(() => {
    const term = query.trim().toLowerCase()
    if (!term) return users
    return users.filter(
      (user) =>
        user.name.toLowerCase().includes(term) ||
        (user.email?.toLowerCase().includes(term) ?? false),
    )
  }, [users, query])

  useOutsideDismiss(containerRef, () => {
    if (closedRef.current) return
    closedRef.current = true
    cancel()
  })

  const selectUser = (userId: string | null) => {
    if (closedRef.current) return
    closedRef.current = true
    commit(userId, 'none')
  }

  return (
    <div
      ref={containerRef}
      role="dialog"
      aria-label={`Select ${column.name}`}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          if (closedRef.current) return
          closedRef.current = true
          cancel()
        }
      }}
      className="absolute left-0 top-full z-30 mt-0.5 w-64 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1.5 shadow-lg"
    >
      <input
        ref={searchRef}
        type="search"
        value={query}
        placeholder="Search people..."
        aria-label={`Search ${column.name}`}
        onChange={(e) => {
          setQuery(e.target.value)
          setActiveIndex(0)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown') {
            e.preventDefault()
            setActiveIndex((prev) =>
              filteredUsers.length === 0 ? 0 : Math.min(filteredUsers.length - 1, prev + 1),
            )
          } else if (e.key === 'ArrowUp') {
            e.preventDefault()
            setActiveIndex((prev) => Math.max(0, prev - 1))
          } else if (e.key === 'Enter') {
            e.preventDefault()
            e.stopPropagation()
            const target = filteredUsers[activeIndex]
            if (target) {
              selectUser(target.id)
            }
          }
        }}
        className="mb-1.5 w-full rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs text-[var(--db-text)] outline-none focus-visible:border-[var(--db-accent)]"
      />
      <div className="max-h-52 space-y-0.5 overflow-y-auto">
        <button
          type="button"
          onClick={() => selectUser(null)}
          className="flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]"
        >
          <span>Unassigned / Clear</span>
        </button>
        {filteredUsers.length === 0 ? (
          <p className="px-2 py-2 text-xs text-[var(--db-text-muted)]">No matching users</p>
        ) : (
          filteredUsers.map((user, idx) => {
            const isSelected = user.id === currentId
            const isActive = idx === activeIndex
            return (
              <button
                key={user.id}
                type="button"
                onClick={() => selectUser(user.id)}
                className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-[var(--db-text)] ${
                  isActive ? 'bg-[var(--db-surface-hover)]' : 'hover:bg-[var(--db-surface-hover)]'
                }`}
              >
                <span
                  aria-hidden="true"
                  className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-[var(--db-accent-soft)] text-[10px] font-semibold text-[var(--db-accent)]"
                >
                  {getUserInitials(user.name)}
                </span>
                <span className="min-w-0 flex-1 truncate">{user.name}</span>
                {isSelected ? (
                  <span aria-hidden="true" className="text-[var(--db-accent)]">
                    ✓
                  </span>
                ) : null}
              </button>
            )
          })
        )}
      </div>
    </div>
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
      column.options?.richText === true && /<[^>]+>/.test(raw) ? stripHtmlToPlainText(raw) : raw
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
      {value == null
        ? '—'
        : column.options?.resultType === 'number'
          ? displayNumberText(value)
          : String(value)}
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
  rating: ratingPlugin,
  collaborator: collaboratorPlugin,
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
