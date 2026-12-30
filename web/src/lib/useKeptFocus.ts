import { useEffect, useState } from 'react'

/**
 * Keeps the focus inside a part whose controls are taken away by what they do:
 * a hidden suggestion, a confirmation that was answered, a form that became
 * its result. A browser then drops the focus to the page, and the next Tab
 * starts at the top.
 *
 * Returns the ref of the part. The focus goes back to the control, if only a
 * dialog over it has gone; else to the item it was in (`item` selects the
 * items), else to the item now at that place, else to the part itself, which
 * therefore takes `tabIndex={-1}`.
 */
export function useKeptFocus(item = 'li') {
  const [part, ref] = useState<HTMLElement | null>(null)
  useEffect(() => {
    if (!part) return
    let last: HTMLElement | null = null
    // The last place that was not in a dialog: a dialog returns there.
    let home: { control: HTMLElement; item: HTMLElement | null; index: number } | null = null
    const items = () => Array.from(part.querySelectorAll<HTMLElement>(item))
    const onFocus = (event: FocusEvent) => {
      const control = event.target
      if (!(control instanceof HTMLElement)) return
      last = control
      const dialog = control.closest('dialog')
      if (dialog && part.contains(dialog)) return
      const all = items()
      const index = all.findIndex((one) => one.contains(control))
      home = { control, item: all[index] ?? null, index }
    }
    // A press elsewhere takes the focus away on purpose.
    const onPress = (event: Event) => {
      if (event.target instanceof Node && !part.contains(event.target)) last = null
    }
    const observer = new MutationObserver(() => {
      if (!last || last.isConnected || document.activeElement !== document.body) return
      last = null
      const all = items()
      const target = home?.control.isConnected
        ? home.control
        : home?.item?.isConnected
          ? home.item
          : home && home.index >= 0
            ? all[Math.min(home.index, all.length - 1)]
            : undefined
      const next = target ?? part
      if (next !== home?.control && !next.hasAttribute('tabindex')) next.tabIndex = -1
      next.focus()
    })
    part.addEventListener('focusin', onFocus)
    document.addEventListener('pointerdown', onPress, true)
    observer.observe(part, { childList: true, subtree: true })
    return () => {
      observer.disconnect()
      part.removeEventListener('focusin', onFocus)
      document.removeEventListener('pointerdown', onPress, true)
    }
  }, [part, item])
  return ref
}
