import { Menu } from '@base-ui/react/menu'
import { MoreHorizontal } from 'lucide-react'
import type { ComponentType, ReactNode } from 'react'

export interface OverflowItem {
  key: string
  label: string
  Icon?: ComponentType<{ size?: number; 'aria-hidden'?: boolean | 'true' }>
  onSelect: () => void
  disabled?: boolean
  danger?: boolean
  /** Makes the item a toggle that is on or off. */
  checked?: boolean
  keyShortcuts?: string
}

const triggerClass =
  'inline-flex min-h-8 min-w-8 shrink-0 items-center justify-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] aria-expanded:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40 max-sm:min-h-11 max-sm:min-w-11'
const itemClass =
  'flex min-h-8 w-full cursor-default items-center gap-2 rounded-md px-2 text-left text-sm font-medium outline-none data-[highlighted]:bg-[var(--db-surface-hover)] data-[disabled]:opacity-40 max-sm:min-h-11'

/**
 * One button that opens a menu of actions. Arrow keys move between the items,
 * Escape closes the menu and returns focus to the button.
 */
export function OverflowMenu({
  label,
  items,
  disabled = false,
  children,
  triggerClassName = triggerClass,
}: {
  /** Names the button and the menu. */
  label: string
  items: readonly OverflowItem[]
  disabled?: boolean
  /** The button's content; three dots by default. */
  children?: ReactNode
  triggerClassName?: string
}) {
  return (
    <Menu.Root>
      <Menu.Trigger
        aria-label={label}
        title={label}
        disabled={disabled}
        className={triggerClassName}
      >
        {children ?? <MoreHorizontal size={16} aria-hidden="true" />}
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner align="end" sideOffset={6} className="z-[80]">
          <Menu.Popup
            aria-label={label}
            className="min-w-48 max-w-[calc(100vw-1rem)] rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1.5 text-[var(--db-text)] shadow-xl outline-none"
          >
            {items.map(
              ({
                key,
                label: itemLabel,
                Icon,
                onSelect,
                disabled: off,
                danger,
                checked,
                keyShortcuts,
              }) => {
                const className = `${itemClass} ${danger ? 'text-[var(--db-danger)]' : ''}`
                const content = (
                  <>
                    {Icon ? <Icon size={15} aria-hidden="true" /> : null}
                    {itemLabel}
                  </>
                )
                return checked === undefined ? (
                  <Menu.Item
                    key={key}
                    disabled={off}
                    onClick={onSelect}
                    aria-keyshortcuts={keyShortcuts}
                    className={className}
                  >
                    {content}
                  </Menu.Item>
                ) : (
                  <Menu.CheckboxItem
                    key={key}
                    checked={checked}
                    disabled={off}
                    onCheckedChange={onSelect}
                    aria-keyshortcuts={keyShortcuts}
                    className={`${className} data-[checked]:bg-[var(--db-accent-soft)]`}
                  >
                    {content}
                  </Menu.CheckboxItem>
                )
              },
            )}
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  )
}
