import {
  type ButtonHTMLAttributes,
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'

const ITEM_SELECTOR =
  '[role="menuitem"]:not(:disabled),[role="menuitemcheckbox"]:not(:disabled),[role="menuitemradio"]:not(:disabled)'
const GAP = 6
const MARGIN = 8

/**
 * A button with a floating panel below it. The panel is fixed to the button's
 * rectangle (so no scrolling parent clips it), right- or left-aligned and kept
 * inside the window. Closes on outside press, Escape and resize.
 */
export function useFloatingPanel(align: 'start' | 'center' | 'end') {
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const close = useCallback((restoreFocus: boolean) => {
    setOpen(false)
    setPos(null)
    if (restoreFocus) triggerRef.current?.focus()
  }, [])

  useLayoutEffect(() => {
    const trigger = triggerRef.current
    const panel = panelRef.current
    if (!open || !trigger || !panel) return
    const rect = trigger.getBoundingClientRect()
    const width = panel.offsetWidth
    let left =
      align === 'end'
        ? rect.right - width
        : align === 'center'
          ? rect.left + (rect.width - width) / 2
          : rect.left
    left = Math.max(MARGIN, Math.min(left, window.innerWidth - width - MARGIN))
    setPos({ top: rect.bottom + GAP, left })
  }, [open, align])

  useEffect(() => {
    if (!open) return
    const onPointer = (event: Event) => {
      const target = event.target
      if (!(target instanceof Node)) return
      if (panelRef.current?.contains(target) || triggerRef.current?.contains(target)) return
      close(false)
    }
    const onResize = () => close(false)
    document.addEventListener('pointerdown', onPointer)
    document.addEventListener('mousedown', onPointer)
    window.addEventListener('resize', onResize)
    return () => {
      document.removeEventListener('pointerdown', onPointer)
      document.removeEventListener('mousedown', onPointer)
      window.removeEventListener('resize', onResize)
    }
  }, [open, close])

  return { open, setOpen, pos, close, triggerRef, panelRef }
}

function Panel({
  panelRef,
  pos,
  className,
  children,
  ...rest
}: {
  panelRef: React.RefObject<HTMLDivElement | null>
  pos: { top: number; left: number } | null
  className: string
  children: ReactNode
} & Omit<React.HTMLAttributes<HTMLDivElement>, 'className'>) {
  return createPortal(
    <div
      ref={panelRef}
      {...rest}
      className={`fixed ${className}`}
      style={{
        top: pos?.top ?? 0,
        left: pos?.left ?? 0,
        visibility: pos ? 'visible' : 'hidden',
      }}
    >
      {children}
    </div>,
    document.body,
  )
}

/** A button that opens a role="menu" panel with arrow-key navigation. */
export function MenuButton({
  label,
  triggerProps,
  trigger,
  align = 'end',
  panelClassName,
  children,
}: {
  /** Names the menu. */
  label: string
  triggerProps: ButtonHTMLAttributes<HTMLButtonElement> & { 'data-testid'?: string }
  trigger: ReactNode
  align?: 'start' | 'center' | 'end'
  panelClassName: string
  /** The menu content; call `close` from an item to close the menu. */
  children: (close: () => void) => ReactNode
}) {
  const { open, setOpen, pos, close, triggerRef, panelRef } = useFloatingPanel(align)
  const menuId = useId()
  /** Set when the menu was opened with ArrowUp, which starts at the last item. */
  const fromEnd = useRef(false)

  // Only once the panel has its place: until then it is hidden, and a hidden
  // element does not take the focus.
  useEffect(() => {
    if (!open || !pos) return
    const items = panelRef.current?.querySelectorAll<HTMLElement>(ITEM_SELECTOR)
    items?.[fromEnd.current ? items.length - 1 : 0]?.focus()
  }, [open, pos, panelRef])

  const openMenu = (atEnd = false) => {
    fromEnd.current = atEnd
    setOpen(true)
  }

  // Also the trigger's, for when the focus is still or again on the button.
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    const items = Array.from(panelRef.current?.querySelectorAll<HTMLElement>(ITEM_SELECTOR) ?? [])
    const current = items.indexOf(document.activeElement as HTMLElement)
    let next = -1
    if (event.key === 'ArrowDown') next = (current + 1) % items.length
    else if (event.key === 'ArrowUp') next = current <= 0 ? items.length - 1 : current - 1
    else if (event.key === 'Home') next = 0
    else if (event.key === 'End') next = items.length - 1
    else if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      close(true)
      return
    } else if (event.key === 'Tab') {
      close(true)
      return
    } else return
    event.preventDefault()
    items[next]?.focus()
  }

  return (
    <>
      <button
        type="button"
        {...triggerProps}
        ref={triggerRef}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => (open ? close(false) : openMenu())}
        onKeyDown={(event) => {
          if (open) {
            onKeyDown(event)
          } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            openMenu(event.key === 'ArrowUp')
          }
        }}
      >
        {trigger}
      </button>
      {open ? (
        <Panel
          panelRef={panelRef}
          pos={pos}
          id={menuId}
          role="menu"
          aria-label={label}
          className={panelClassName}
          onKeyDown={onKeyDown}
        >
          {children(() => close(true))}
        </Panel>
      ) : null}
    </>
  )
}

/** One entry of a MenuButton: an action, a toggle or one of several choices. */
export function MenuEntry({
  role = 'menuitem',
  checked,
  className,
  children,
  ...rest
}: {
  role?: 'menuitem' | 'menuitemcheckbox' | 'menuitemradio'
  checked?: boolean
  className: string
  children: ReactNode
} & Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'role' | 'className'>) {
  return (
    // biome-ignore lint/a11y/useAriaPropsSupportedByRole: the role is set from a prop and is always a menu item role
    <button
      type="button"
      {...rest}
      role={role}
      aria-disabled={rest.disabled || undefined}
      aria-checked={role === 'menuitem' ? undefined : (checked ?? false)}
      tabIndex={-1}
      className={className}
    >
      {children}
    </button>
  )
}

/** A button that opens a dialog-like panel; Escape and an outside press close it. */
export function PopoverButton({
  label,
  triggerProps,
  trigger,
  align = 'start',
  panelClassName,
  children,
}: {
  label: string
  triggerProps: ButtonHTMLAttributes<HTMLButtonElement>
  trigger: ReactNode
  align?: 'start' | 'center' | 'end'
  panelClassName: string
  children: ReactNode
}) {
  const { open, setOpen, pos, close, triggerRef, panelRef } = useFloatingPanel(align)
  const panelId = useId()
  const onEscape = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== 'Escape' || !open) return
    event.preventDefault()
    event.stopPropagation()
    close(true)
  }
  return (
    <>
      <button
        type="button"
        {...triggerProps}
        ref={triggerRef}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        onClick={() => (open ? close(false) : setOpen(true))}
        onKeyDown={onEscape}
      >
        {trigger}
      </button>
      {open ? (
        <Panel
          panelRef={panelRef}
          pos={pos}
          id={panelId}
          role="dialog"
          aria-label={label}
          className={panelClassName}
          onKeyDown={onEscape}
        >
          {children}
        </Panel>
      ) : null}
    </>
  )
}
