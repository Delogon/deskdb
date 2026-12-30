import { ArrowLeft, ArrowRight, Copy, EyeOff, Pencil, Trash2, X } from 'lucide-react'
import {
  type ComponentType,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useI18n } from '../lib/i18n'

export interface FieldHeaderMenuField {
  id: string
  name: string
  type: string
  description?: string
  required?: boolean
  unique?: boolean
  isPrimary?: boolean
  readOnly?: boolean
  /** Set while the field's type is converted in the background. */
  converting?: { label: string }
}

export interface FieldHeaderMenuProps {
  field: FieldHeaderMenuField | null
  anchorRect: {
    top: number
    left: number
    bottom: number
    right: number
    width: number
    height: number
  } | null
  onClose: () => void
  /** A last entry of its own, such as a suggestion; it closes the menu itself. */
  hint?: ReactNode
  /** The field actions; each is left out of the menu when not given. */
  onEdit?: (field: FieldHeaderMenuField) => void
  onDuplicate?: (field: FieldHeaderMenuField) => void
  onHide?: (field: FieldHeaderMenuField) => void
  onTrash?: (field: FieldHeaderMenuField) => void
  /** Stops the background conversion of the field. */
  onCancelConversion?: (field: FieldHeaderMenuField) => void
  /** Moves the column one place; the single-pointer alternative to dragging it (WCAG 2.5.7). */
  onMoveLeft?: (field: FieldHeaderMenuField) => void
  onMoveRight?: (field: FieldHeaderMenuField) => void
}

interface AnchorRect {
  top: number
  left: number
  bottom: number
  right: number
  width: number
  height: number
}

interface MenuItemConfig {
  id: 'edit' | 'duplicate' | 'hide' | 'trash' | 'cancelConversion' | 'moveLeft' | 'moveRight'
  label: string
  icon: ComponentType<{ className?: string; 'aria-hidden'?: boolean }>
  danger?: boolean
  dividerBefore?: boolean
  onSelect: (field: FieldHeaderMenuField) => void
}

const SYSTEM_FIELD_TYPES = new Set([
  'createdTime',
  'lastModifiedTime',
  'createdBy',
  'lastModifiedBy',
])

const VIEWPORT_PADDING = 8
const ANCHOR_OFFSET = 4
const FALLBACK_MENU_WIDTH = 240
const FALLBACK_MENU_HEIGHT = 220

function clamp(value: number, min: number, max: number): number {
  return Math.max(min, Math.min(value, Math.max(min, max)))
}

function computeMenuPosition(
  anchorRect: AnchorRect,
  menuWidth: number,
  menuHeight: number,
): { top: number; left: number } {
  if (typeof window === 'undefined') {
    return { top: anchorRect.bottom + ANCHOR_OFFSET, left: anchorRect.left }
  }

  const width = menuWidth > 0 ? menuWidth : FALLBACK_MENU_WIDTH
  const height = menuHeight > 0 ? menuHeight : FALLBACK_MENU_HEIGHT

  const left = clamp(
    anchorRect.left,
    VIEWPORT_PADDING,
    window.innerWidth - width - VIEWPORT_PADDING,
  )

  const belowTop = anchorRect.bottom + ANCHOR_OFFSET
  const aboveTop = anchorRect.top - height - ANCHOR_OFFSET
  const fitsBelow = belowTop + height <= window.innerHeight - VIEWPORT_PADDING
  const fitsAbove = aboveTop >= VIEWPORT_PADDING

  const desiredTop = !fitsBelow && fitsAbove ? aboveTop : belowTop
  const top = clamp(desiredTop, VIEWPORT_PADDING, window.innerHeight - height - VIEWPORT_PADDING)

  return { top, left }
}

/**
 * Floating column header action menu (`role="menu"`) anchored to a column header,
 * with viewport clamping, outside-click / Escape dismissal, focus restoration,
 * and ArrowUp / ArrowDown keyboard navigation.
 */
export function FieldHeaderMenu({
  field,
  anchorRect,
  onClose,
  onEdit,
  onDuplicate,
  onHide,
  onTrash,
  onCancelConversion,
  onMoveLeft,
  onMoveRight,
  hint,
}: FieldHeaderMenuProps) {
  const { t } = useI18n()
  const isOpen = field !== null && anchorRect !== null
  const headerId = useId()
  const menuRef = useRef<HTMLDivElement>(null)
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([])
  const previousFocusRef = useRef<HTMLElement | null>(null)
  const wasOpenRef = useRef(false)
  const closedByOutsidePointerRef = useRef(false)

  const [position, setPosition] = useState<{ top: number; left: number }>(() =>
    anchorRect ? computeMenuPosition(anchorRect, 0, 0) : { top: 0, left: 0 },
  )

  const items = useMemo<MenuItemConfig[]>(() => {
    if (!field) return []
    const list: MenuItemConfig[] = []
    if (field.converting) {
      // The field is being converted: the server refuses edits, copies of the
      // field's definition and the trash until it ends, so the menu offers
      // what the field is doing, and a way out.
      if (onCancelConversion) {
        list.push({
          id: 'cancelConversion',
          label: `${t.fieldConversionCancel} (${field.converting.label})`,
          icon: X,
          onSelect: onCancelConversion,
        })
      }
      if (onHide) {
        list.push({ id: 'hide', label: t.fieldHideInView, icon: EyeOff, onSelect: onHide })
      }
      return list
    }
    if (onEdit) {
      list.push({
        id: 'edit',
        label: t.fieldEditMenu,
        icon: Pencil,
        onSelect: onEdit,
      })
    }
    if (onDuplicate && !SYSTEM_FIELD_TYPES.has(field.type)) {
      list.push({
        id: 'duplicate',
        label: t.fieldDuplicateMenu,
        icon: Copy,
        onSelect: onDuplicate,
      })
    }
    if (onMoveLeft) {
      list.push({ id: 'moveLeft', label: t.fieldMoveLeft, icon: ArrowLeft, onSelect: onMoveLeft })
    }
    if (onMoveRight) {
      list.push({
        id: 'moveRight',
        label: t.fieldMoveRight,
        icon: ArrowRight,
        onSelect: onMoveRight,
      })
    }
    if (onHide) {
      list.push({
        id: 'hide',
        label: t.fieldHideInView,
        icon: EyeOff,
        onSelect: onHide,
      })
    }
    if (onTrash) {
      list.push({
        id: 'trash',
        label: t.moveToTrash,
        icon: Trash2,
        danger: true,
        dividerBefore: list.length > 0,
        onSelect: onTrash,
      })
    }
    return list
  }, [field, onCancelConversion, onDuplicate, onEdit, onHide, onMoveLeft, onMoveRight, onTrash, t])

  const restoreFocusIfNeeded = useCallback(() => {
    const prev = previousFocusRef.current
    if (prev?.isConnected) {
      prev.focus()
    }
  }, [])

  const updatePosition = useCallback(() => {
    if (!anchorRect) return
    const rect = menuRef.current?.getBoundingClientRect()
    setPosition(computeMenuPosition(anchorRect, rect?.width ?? 0, rect?.height ?? 0))
  }, [anchorRect])

  useLayoutEffect(() => {
    if (!isOpen) return
    updatePosition()
  }, [isOpen, updatePosition])

  useEffect(() => {
    if (isOpen && !wasOpenRef.current) {
      closedByOutsidePointerRef.current = false
      previousFocusRef.current =
        document.activeElement instanceof HTMLElement ? document.activeElement : null
    } else if (!isOpen && wasOpenRef.current) {
      if (!closedByOutsidePointerRef.current && document.activeElement === document.body) {
        restoreFocusIfNeeded()
      }
      closedByOutsidePointerRef.current = false
    }
    wasOpenRef.current = isOpen
  }, [isOpen, restoreFocusIfNeeded])

  const fieldId = field?.id

  useEffect(() => {
    if (!isOpen || !fieldId) return
    itemRefs.current = itemRefs.current.slice(0, items.length)
    itemRefs.current[0]?.focus()
  }, [isOpen, fieldId, items.length])

  useEffect(() => {
    if (!isOpen) return

    const handlePointerDown = (e: PointerEvent) => {
      const target = e.target
      if (target instanceof Node && menuRef.current?.contains(target)) {
        return
      }
      closedByOutsidePointerRef.current = true
      onClose()
    }

    const handleDocumentKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        restoreFocusIfNeeded()
        onClose()
      }
    }

    const handleWindowChange = () => {
      updatePosition()
    }

    document.addEventListener('pointerdown', handlePointerDown, true)
    document.addEventListener('keydown', handleDocumentKeyDown)
    window.addEventListener('resize', handleWindowChange)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown, true)
      document.removeEventListener('keydown', handleDocumentKeyDown)
      window.removeEventListener('resize', handleWindowChange)
    }
  }, [isOpen, onClose, restoreFocusIfNeeded, updatePosition])

  const handleKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      restoreFocusIfNeeded()
      onClose()
      return
    }

    const entries = e.currentTarget.querySelectorAll<HTMLElement>('[role="menuitem"]')
    const count = entries.length
    if (count === 0) return

    const currentIndex = [...entries].indexOf(document.activeElement as HTMLElement)

    if (e.key === 'ArrowDown') {
      e.preventDefault()
      const nextIndex = currentIndex >= 0 ? (currentIndex + 1) % count : 0
      entries[nextIndex]?.focus()
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      const prevIndex = currentIndex >= 0 ? (currentIndex - 1 + count) % count : count - 1
      entries[prevIndex]?.focus()
    } else if (e.key === 'Home') {
      e.preventDefault()
      entries[0]?.focus()
    } else if (e.key === 'End') {
      e.preventDefault()
      entries[count - 1]?.focus()
    }
  }

  if (!field || !anchorRect) {
    return null
  }

  return (
    <div
      ref={menuRef}
      role="menu"
      aria-labelledby={headerId}
      tabIndex={-1}
      onKeyDown={handleKeyDown}
      style={{ top: position.top, left: position.left }}
      className="fixed z-50 w-60 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] py-1 text-[var(--db-text)] shadow-xl outline-none"
    >
      <div className="border-b border-[var(--db-border-subtle)] px-3 py-2">
        <div className="flex items-center justify-between gap-2">
          <span id={headerId} className="truncate text-xs font-semibold text-[var(--db-text)]">
            {field.name}
          </span>
          {field.required || field.unique ? (
            <div className="flex shrink-0 items-center gap-1">
              {field.required ? (
                <span className="rounded-md bg-[var(--db-accent-soft)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--db-accent)]">
                  {t.fieldRequiredTag}
                </span>
              ) : null}
              {field.unique ? (
                <span className="rounded-md bg-[var(--db-surface-muted)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--db-text-muted)]">
                  {t.fieldUniqueTag}
                </span>
              ) : null}
            </div>
          ) : null}
        </div>
        {field.description ? (
          <p className="mt-1 line-clamp-2 break-words text-xs text-[var(--db-text-muted)]">
            {field.description}
          </p>
        ) : null}
      </div>

      <div className="py-1">
        {items.map((item, index) => {
          const Icon = item.icon
          return (
            <div key={item.id}>
              {item.dividerBefore ? (
                <hr className="my-1 border-0 border-t border-[var(--db-border-subtle)]" />
              ) : null}
              <button
                ref={(el) => {
                  itemRefs.current[index] = el
                }}
                type="button"
                role="menuitem"
                onClick={() => {
                  onClose()
                  item.onSelect(field)
                }}
                className={`flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-sm transition-colors focus-visible:outline-2 focus-visible:outline-offset-[-2px] ${
                  item.danger
                    ? 'text-[var(--db-danger)] hover:bg-[var(--db-danger-soft)] focus:bg-[var(--db-danger-soft)] focus-visible:outline-[var(--db-danger)]'
                    : 'text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus:bg-[var(--db-surface-hover)] focus-visible:outline-[var(--db-accent)]'
                }`}
              >
                <Icon aria-hidden={true} className="h-3.5 w-3.5 shrink-0" />
                <span>{item.label}</span>
              </button>
            </div>
          )
        })}
        {hint}
      </div>
    </div>
  )
}
