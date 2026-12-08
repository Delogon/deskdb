import { Check } from 'lucide-react'
import type { ReactNode } from 'react'
import { MenuButton, MenuEntry } from './MenuKit'

export interface ShellMenuItem {
  id: string
  label: string
  icon?: ReactNode
  onSelect: () => void
  /** Makes the item a toggle or one choice of a group, with this state. */
  checked?: boolean
  /** One of several exclusive choices (a radio) instead of an on/off toggle. */
  radio?: boolean
  danger?: boolean
}

export interface ShellMenuSection {
  id: string
  /** Names the group of items. */
  label?: string
  items: readonly ShellMenuItem[]
}

const itemClass =
  'flex min-h-9 w-full cursor-default items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-sm text-[var(--db-text)] outline-none select-none hover:bg-[var(--db-surface-hover)] focus:bg-[var(--db-surface-hover)] max-md:min-h-11'
const dangerClass =
  'text-[var(--db-danger)] hover:bg-[var(--db-danger-soft)] focus:bg-[var(--db-danger-soft)]'

function renderItem(item: ShellMenuItem, close: () => void) {
  return (
    <MenuEntry
      key={item.id}
      role={
        item.checked === undefined ? 'menuitem' : item.radio ? 'menuitemradio' : 'menuitemcheckbox'
      }
      checked={item.checked}
      className={`${itemClass} ${item.danger ? dangerClass : ''}`}
      onClick={() => {
        close()
        item.onSelect()
      }}
    >
      <span aria-hidden="true" className="flex h-4 w-4 shrink-0">
        {item.icon}
      </span>
      <span className="min-w-0 flex-1 truncate">{item.label}</span>
      {item.checked ? <Check aria-hidden="true" className="h-4 w-4 shrink-0" /> : null}
    </MenuEntry>
  )
}

/** A button that opens a keyboard-operable menu of labelled actions, in groups. */
export function ShellMenu({
  trigger,
  triggerProps,
  sections,
  align = 'end',
}: {
  trigger: ReactNode
  triggerProps: { 'aria-label'?: string; title?: string; className: string; 'data-testid'?: string }
  sections: readonly ShellMenuSection[]
  align?: 'start' | 'center' | 'end'
}) {
  const visible = sections.filter((section) => section.items.length > 0)
  return (
    <MenuButton
      label={triggerProps['aria-label'] ?? triggerProps.title ?? ''}
      triggerProps={triggerProps}
      trigger={trigger}
      align={align}
      panelClassName="z-50 max-h-[80vh] min-w-56 max-w-[calc(100vw-1rem)] overflow-y-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-1 shadow-lg outline-none"
    >
      {(close) =>
        visible.map((section, index) => (
          // biome-ignore lint/a11y/useSemanticElements: a fieldset is not allowed inside a menu
          <div
            key={section.id}
            role="group"
            aria-label={section.label}
            className={
              index > 0 ? 'mt-1 border-t border-[var(--db-border-subtle)] pt-1' : undefined
            }
          >
            {section.label ? (
              <div
                role="presentation"
                className="px-2.5 pt-1.5 pb-1 text-[11px] font-medium tracking-wide text-[var(--db-text-muted)] uppercase"
              >
                {section.label}
              </div>
            ) : null}
            {section.items.map((item) => renderItem(item, close))}
          </div>
        ))
      }
    </MenuButton>
  )
}
