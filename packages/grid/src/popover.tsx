import {
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
} from 'react'
import { createPortal } from 'react-dom'

/** Calls `onDismiss` when a pointer goes down outside the element. */
export function useOutsideDismiss(ref: RefObject<HTMLElement | null>, onDismiss: () => void) {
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

/**
 * The close-once protocol of a popover editor: whichever of commit, cancel or
 * a dismissal comes first wins, and the rest are ignored. `closed` also tells
 * an async step that the editor is gone.
 */
export function useEditorSession(
  commit: (value: unknown, move: 'down' | 'right' | 'left' | 'none') => void,
  cancel: () => void,
) {
  const closed = useRef(false)

  useEffect(() => {
    closed.current = false
    return () => {
      closed.current = true
    }
  }, [])

  const finishCancel = useCallback(() => {
    if (closed.current) return
    closed.current = true
    cancel()
  }, [cancel])

  const finishCommit = useCallback(
    (value: unknown, move: 'down' | 'right' | 'left' | 'none' = 'none') => {
      if (closed.current) return
      closed.current = true
      commit(value, move)
    },
    [commit],
  )

  return { commit: finishCommit, cancel: finishCancel, closed }
}

/** A popover fixed under the cell that renders it, kept inside the window. */
export function SelectPopover({
  children,
  containerRef,
  label,
  busy,
  onDismiss,
  onKeyDown,
  width = 240,
}: {
  children: ReactNode
  containerRef: RefObject<HTMLDivElement | null>
  label: string
  busy: boolean
  onDismiss: () => void
  onKeyDown: (event: KeyboardEvent<HTMLDivElement>) => void
  width?: number
}) {
  const anchorRef = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const cell = anchorRef.current?.parentElement
    const popup = containerRef.current
    if (!cell || !popup) return
    const position = () => {
      const rect = cell.getBoundingClientRect()
      const below = window.innerHeight - rect.bottom - 8
      const above = rect.top - 8
      const opensAbove = below < popup.scrollHeight && above > below
      const popupWidth = Math.min(width, window.innerWidth - 16)
      popup.style.width = `${popupWidth}px`
      popup.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - popupWidth - 8))}px`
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
  }, [containerRef, width])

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
