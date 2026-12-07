import { useEffect, useRef } from 'react'
import { getSelectOptions } from '../format.ts'
import { SelectPopover, useEditorSession, useOutsideDismiss } from '../popover.tsx'
import type { CellEditContext } from '../types.ts'
import { defaultSelectLabels, useOptionSearch, useQuickCreate } from './selectSearch.ts'

export function SingleSelectEditor({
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
  const containerRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const session = useEditorSession(commit, cancel)

  useEffect(() => {
    searchRef.current?.focus()
  }, [])

  const { query, setQuery, trimmed, filtered, exactMatch, canCreate } = useOptionSearch(
    options,
    initialInput,
    Boolean(onCreateSelectOption),
  )
  const quick = useQuickCreate({
    column,
    name: trimmed,
    create: onCreateSelectOption,
    closed: session.closed,
    onCreated: (created) => session.commit(created.id),
  })
  const { creating, createError, setCreateError } = quick

  const dismiss = () => {
    if (!creating) session.cancel()
  }
  useOutsideDismiss(containerRef, dismiss)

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
            const match = exactMatch ?? filtered[0]
            if (match) {
              session.commit(match.id)
            } else if (canCreate) {
              void quick.run()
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
            onClick={() => session.commit(null)}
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
            onClick={() => session.commit(opt.id)}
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
            onClick={() => void quick.run()}
            className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] disabled:opacity-60"
          >
            <span>+ {labels.create(trimmed)}</span>
          </button>
        ) : null}
      </div>
    </SelectPopover>
  )
}
