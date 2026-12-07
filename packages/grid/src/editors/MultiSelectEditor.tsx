import { useEffect, useMemo, useRef, useState } from 'react'
import { getSelectOptions } from '../format.ts'
import { SelectPopover, useEditorSession, useOutsideDismiss } from '../popover.tsx'
import type { CellEditContext, SelectOption } from '../types.ts'
import { defaultSelectLabels, useOptionSearch, useQuickCreate } from './selectSearch.ts'

export function MultiSelectEditor({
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
  const [localCreated, setLocalCreated] = useState<SelectOption[]>([])
  const selectedRef = useRef<string[]>(selected)
  selectedRef.current = selected

  const containerRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const session = useEditorSession(commit, cancel)

  useEffect(() => {
    searchRef.current?.focus()
  }, [])

  const allOptions = useMemo(() => {
    const seen = new Set(options.map((o) => o.id))
    return [...options, ...localCreated.filter((o) => !seen.has(o.id))]
  }, [options, localCreated])

  const commitSelection = (nextIds: string[]) => {
    const unchanged =
      nextIds.length === initialIds.length && nextIds.every((id, idx) => id === initialIds[idx])
    if (unchanged) session.commit(value ?? null, 'none')
    else session.commit(nextIds.length === 0 ? null : nextIds, 'none')
  }

  const { query, setQuery, trimmed, filtered, exactMatch, canCreate } = useOptionSearch(
    allOptions,
    initialInput,
    Boolean(onCreateSelectOption),
  )
  const quick = useQuickCreate({
    column,
    name: trimmed,
    create: onCreateSelectOption,
    closed: session.closed,
    onCreated: (created) => {
      setLocalCreated((prev) => [...prev, created])
      setSelected((prev) => (prev.includes(created.id) ? prev : [...prev, created.id]))
      setQuery('')
      searchRef.current?.focus()
    },
  })
  const { creating, createError, setCreateError } = quick

  const dismiss = () => {
    if (!creating) commitSelection(selectedRef.current)
  }
  useOutsideDismiss(containerRef, dismiss)

  const toggleOption = (id: string) => {
    setSelected((prev) => (prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id]))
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
          session.cancel()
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
              void quick.run()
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
              onClick={() => void quick.run()}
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
