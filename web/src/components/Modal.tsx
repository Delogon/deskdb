import { X } from 'lucide-react'
import { type ReactNode, useEffect, useId, useRef } from 'react'

export interface ModalProps {
  open: boolean
  onClose: () => void
  title: string
  closeLabel: string
  children: ReactNode
  maxWidthClass?: string
  placement?: 'center' | 'right'
  /** Whether a click beside the dialog closes it. Off where that would lose something. */
  lightDismiss?: boolean
  /** Ignore Escape while the dialog holds something that cannot be had again. */
  keepOnEscape?: boolean
}

/**
 * Native modal `<dialog>` wrapper following modern web standards:
 * showModal() top-layer + focus containment, `closedby="any"` with pointer fallback,
 * and automatic returnValue reset.
 */
export function Modal({
  open,
  onClose,
  title,
  closeLabel,
  children,
  maxWidthClass = 'max-w-md',
  placement = 'center',
  lightDismiss = true,
  keepOnEscape = false,
}: ModalProps) {
  const dialogRef = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  const pressedOutside = useRef(false)

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    if (open && !dialog.open) {
      dialog.showModal()
      if (placement === 'center') {
        requestAnimationFrame(() => {
          const firstInput = dialog.querySelector<HTMLElement>(
            'input:not([type="hidden"]):not([disabled]), select:not([disabled]), textarea:not([disabled])',
          )
          firstInput?.focus()
        })
      }
    } else if (!open && dialog.open) {
      dialog.close()
    }
  }, [open, placement])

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
      {...({
        closedby: keepOnEscape ? 'none' : lightDismiss ? 'any' : 'closerequest',
      } as Record<string, string>)}
      // Safari has no closedby, and Escape there is stopped at the key.
      onKeyDown={(event) => {
        if (keepOnEscape && event.key === 'Escape') event.preventDefault()
      }}
      onClose={(event) => {
        if (event.target !== event.currentTarget) return
        if (dialogRef.current) {
          dialogRef.current.returnValue = ''
        }
        onClose()
      }}
      onPointerDown={(e) => {
        if (e.target instanceof Element && e.target.closest('dialog') !== e.currentTarget) return
        if (lightDismiss && !('closedBy' in HTMLDialogElement.prototype)) {
          pressedOutside.current = isOutside(e)
        }
      }}
      onPointerUp={(e) => {
        if (e.target instanceof Element && e.target.closest('dialog') !== e.currentTarget) return
        if (
          !('closedBy' in HTMLDialogElement.prototype) &&
          pressedOutside.current &&
          isOutside(e)
        ) {
          dialogRef.current?.close()
        }
        pressedOutside.current = false
      }}
      className={`border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-0 text-[var(--db-text)] shadow-2xl ${
        placement === 'right'
          ? 'fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-dvh w-full max-w-full overflow-y-auto sm:max-w-lg sm:rounded-l-2xl'
          : `m-auto w-[calc(100%-2rem)] ${maxWidthClass} rounded-2xl`
      }`}
    >
      <div className="flex items-center justify-between border-b border-[var(--db-border-subtle)] px-5 py-4">
        <h1 id={titleId} className="text-base font-semibold tracking-tight">
          {title}
        </h1>
        <button
          type="button"
          onClick={() => dialogRef.current?.close()}
          aria-label={closeLabel}
          className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          <X aria-hidden="true" className="h-4 w-4" />
        </button>
      </div>
      <div className="p-5">{children}</div>
    </dialog>
  )
}
