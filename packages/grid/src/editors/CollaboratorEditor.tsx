import { useEffect, useMemo, useRef, useState } from 'react'
import { getUserInitials } from '../format.ts'
import { useEditorSession, useOutsideDismiss } from '../popover.tsx'
import type { CellEditContext } from '../types.ts'

export function CollaboratorEditor({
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
  const session = useEditorSession(commit, cancel)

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

  useOutsideDismiss(containerRef, session.cancel)

  const selectUser = (userId: string | null) => {
    session.commit(userId, 'none')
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
          session.cancel()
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
