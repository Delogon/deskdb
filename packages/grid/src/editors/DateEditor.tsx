import { useEffect, useRef, useState } from 'react'
import type { CellEditContext } from '../types.ts'

export function DateEditor({ value, column, commit, cancel }: CellEditContext) {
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
