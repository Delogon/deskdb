import { Search } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useI18n } from '../lib/i18n'

export interface PaletteCommand {
  id: string
  label: string
  group: string
  shortcut?: string
  onSelect: () => void
}

export function CommandPalette({
  open,
  onClose,
  commands,
}: {
  open: boolean
  onClose: () => void
  commands: readonly PaletteCommand[]
}) {
  const { t } = useI18n()
  const dialogRef = useRef<HTMLDialogElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  const titleId = useId()
  const pressedOutside = useRef(false)

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    if (open && !dialog.open) {
      setQuery('')
      setActiveIndex(0)
      dialog.showModal()
      requestAnimationFrame(() => inputRef.current?.focus())
    } else if (!open && dialog.open) {
      dialog.close()
    }
  }, [open])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return commands
    return commands.filter(
      (cmd) => cmd.label.toLowerCase().includes(q) || cmd.group.toLowerCase().includes(q),
    )
  }, [commands, query])

  const safeIndex = filtered.length > 0 ? Math.min(activeIndex, filtered.length - 1) : 0

  const runCommand = (cmd: PaletteCommand) => {
    dialogRef.current?.close()
    cmd.onSelect()
  }

  const isOutside = (e: React.PointerEvent<HTMLDialogElement>) => {
    const dialog = dialogRef.current
    if (!dialog) return false
    const r = dialog.getBoundingClientRect()
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom
  }

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      {...({ closedby: 'any' } as Record<string, string>)}
      onClose={() => {
        if (dialogRef.current) dialogRef.current.returnValue = ''
        onClose()
      }}
      onPointerDown={(e) => {
        if (!('closedBy' in HTMLDialogElement.prototype)) {
          pressedOutside.current = isOutside(e)
        }
      }}
      onPointerUp={(e) => {
        if (
          !('closedBy' in HTMLDialogElement.prototype) &&
          pressedOutside.current &&
          isOutside(e)
        ) {
          dialogRef.current?.close()
        }
        pressedOutside.current = false
      }}
      className="mx-auto mt-20 w-[calc(100%-2rem)] max-w-lg rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-0 text-[var(--db-text)] shadow-2xl"
    >
      <h1 id={titleId} className="sr-only">
        {t.commandPalette}
      </h1>
      <div className="flex items-center gap-2.5 border-b border-[var(--db-border)] px-4 py-3">
        <Search aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--db-text-muted)]" />
        <input
          ref={inputRef}
          type="search"
          value={query}
          aria-label={t.commandPalette}
          placeholder={t.commandPlaceholder}
          onChange={(e) => {
            setQuery(e.target.value)
            setActiveIndex(0)
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault()
              setActiveIndex((i) => (filtered.length > 0 ? (i + 1) % filtered.length : 0))
            } else if (e.key === 'ArrowUp') {
              e.preventDefault()
              setActiveIndex((i) =>
                filtered.length > 0 ? (i - 1 + filtered.length) % filtered.length : 0,
              )
            } else if (e.key === 'Enter' && filtered[safeIndex]) {
              e.preventDefault()
              runCommand(filtered[safeIndex])
            }
          }}
          className="w-full bg-transparent text-sm text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] outline-none"
        />
        <kbd className="rounded border border-[var(--db-border)] px-1.5 py-0.5 text-[11px] text-[var(--db-text-muted)]">
          Esc
        </kbd>
      </div>
      <ul className="max-h-80 overflow-y-auto p-2" aria-label={t.commandPalette}>
        {filtered.length === 0 ? (
          <li className="px-3 py-6 text-center text-sm text-[var(--db-text-muted)]">
            {t.noCommands}
          </li>
        ) : (
          filtered.map((cmd, idx) => (
            <li key={cmd.id}>
              <button
                type="button"
                aria-current={idx === safeIndex ? 'true' : undefined}
                onClick={() => runCommand(cmd)}
                onMouseEnter={() => setActiveIndex(idx)}
                className={`flex w-full items-center justify-between rounded-lg px-3 py-2 text-left text-sm ${
                  idx === safeIndex
                    ? 'bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                    : 'text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]'
                }`}
              >
                <span className="truncate">{cmd.label}</span>
                <span className="ml-3 shrink-0 text-xs text-[var(--db-text-muted)]">
                  {cmd.shortcut ?? cmd.group}
                </span>
              </button>
            </li>
          ))
        )}
      </ul>
    </dialog>
  )
}
