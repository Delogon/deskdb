import { Download, MoreHorizontal } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { fill, useI18n } from '../lib/i18n'

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

interface BaseTemplateMenuProps {
  /** The name of the base, as the menu's label says. */
  name: string
  /** Disables the actions while another change is under way. */
  pending?: boolean
  /**
   * Stores the base as a template file; with records the file also holds what
   * the tables hold. The callback runs the download and throws when the server
   * refuses it.
   */
  onExport: (includeRecords: boolean) => Promise<void>
}

/**
 * Export a base as a template, as one button that lists the two ways: the
 * structure alone, or with the records. A template never holds personal
 * views, published form links or workspace members, whatever is chosen.
 */
export function BaseTemplateMenu({ name, pending = false, onExport }: BaseTemplateMenuProps) {
  const { t } = useI18n()
  const ref = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const labelId = useId()

  useEffect(() => {
    if (!open) return
    const dismissOutside = (event: PointerEvent) => {
      if (event.target instanceof Node && !ref.current?.contains(event.target)) setOpen(false)
    }
    const dismissOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        trigger.current?.focus()
      }
    }
    window.addEventListener('pointerdown', dismissOutside)
    window.addEventListener('keydown', dismissOnEscape)
    return () => {
      window.removeEventListener('pointerdown', dismissOutside)
      window.removeEventListener('keydown', dismissOnEscape)
    }
  }, [open])

  const disabled = busy || pending
  const choose = async (includeRecords: boolean) => {
    setOpen(false)
    setBusy(true)
    try {
      await onExport(includeRecords)
    } finally {
      setBusy(false)
    }
  }
  const actions = [
    { label: t.exportTemplate, includeRecords: false },
    { label: t.exportTemplateWithRecords, includeRecords: true },
  ]

  return (
    <div ref={ref} className="relative inline-flex items-center">
      <button
        ref={trigger}
        type="button"
        aria-expanded={open}
        aria-haspopup="menu"
        // The name starts with the visible text (WCAG 2.5.3, label in name).
        aria-label={`${t.exportTemplate}: ${name}`}
        title={fill(t.exportTemplateOf, { name })}
        onClick={() => setOpen(!open)}
        disabled={disabled}
        className={button}
      >
        <Download size={16} aria-hidden="true" />
        {t.exportTemplate}
        <MoreHorizontal size={14} aria-hidden="true" />
      </button>
      {open ? (
        <div
          role="menu"
          aria-labelledby={labelId}
          className="absolute top-full right-0 z-[60] mt-1.5 w-64 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1.5 shadow-xl"
        >
          <span id={labelId} className="sr-only">
            {fill(t.exportTemplateOf, { name })}
          </span>
          {actions.map(({ label, includeRecords }) => (
            <button
              key={label}
              type="button"
              role="menuitem"
              className={`${button} w-full font-medium`}
              onClick={() => void choose(includeRecords)}
              disabled={disabled}
            >
              {label}
            </button>
          ))}
        </div>
      ) : null}
    </div>
  )
}
