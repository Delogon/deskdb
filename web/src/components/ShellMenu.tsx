import { Menu } from '@base-ui/react/menu'
import { Check } from 'lucide-react'
import type { ReactNode } from 'react'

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
  'flex min-h-9 w-full cursor-default items-center gap-2.5 rounded-md px-2.5 py-1.5 text-sm text-[var(--db-text)] outline-none select-none data-[highlighted]:bg-[var(--db-surface-hover)] max-md:min-h-11'
const dangerClass = 'text-[var(--db-danger)] data-[highlighted]:bg-[var(--db-danger-soft)]'

function renderItem(item: ShellMenuItem) {
  const className = `${itemClass} ${item.danger ? dangerClass : ''}`
  const content = (
    <>
      <span aria-hidden="true" className="flex h-4 w-4 shrink-0">
        {item.icon}
      </span>
      <span className="min-w-0 flex-1 truncate">{item.label}</span>
      {item.checked ? <Check aria-hidden="true" className="h-4 w-4 shrink-0" /> : null}
    </>
  )
  if (item.checked === undefined) {
    return (
      <Menu.Item key={item.id} className={className} onClick={item.onSelect}>
        {content}
      </Menu.Item>
    )
  }
  if (item.radio) {
    return (
      <Menu.RadioItem key={item.id} className={className} value={item.id} closeOnClick>
        {content}
      </Menu.RadioItem>
    )
  }
  return (
    <Menu.CheckboxItem
      key={item.id}
      className={className}
      checked={item.checked}
      onCheckedChange={() => item.onSelect()}
      closeOnClick
    >
      {content}
    </Menu.CheckboxItem>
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
    <Menu.Root>
      <Menu.Trigger {...triggerProps}>{trigger}</Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner sideOffset={6} align={align} className="z-50">
          <Menu.Popup className="max-h-[80vh] min-w-56 max-w-[calc(100vw-1rem)] overflow-y-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-1 shadow-lg outline-none">
            {visible.map((section, index) => (
              <Menu.Group key={section.id}>
                {index > 0 ? (
                  <Menu.Separator className="my-1 h-px bg-[var(--db-border-subtle)]" />
                ) : null}
                {section.label ? (
                  <Menu.GroupLabel className="px-2.5 pt-1.5 pb-1 text-[11px] font-medium tracking-wide text-[var(--db-text-muted)] uppercase">
                    {section.label}
                  </Menu.GroupLabel>
                ) : null}
                {section.items.some((item) => item.radio) ? (
                  <Menu.RadioGroup
                    value={section.items.find((item) => item.checked)?.id ?? ''}
                    onValueChange={(id) => section.items.find((item) => item.id === id)?.onSelect()}
                  >
                    {section.items.map(renderItem)}
                  </Menu.RadioGroup>
                ) : (
                  section.items.map(renderItem)
                )}
              </Menu.Group>
            ))}
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  )
}
