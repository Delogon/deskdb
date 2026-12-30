// Where the focus goes when what had it is gone.
import { type RefObject, useEffect, useState } from 'react'

/**
 * For a button of a list entry, before the entry moves or goes. Afterwards the
 * button of the same kind (`data-list`) at `to` has the focus, or what adds an
 * entry. The list is marked with `data-focus-scope`.
 */
export function keepInList(button: HTMLElement, kind: string, to?: number) {
  const scope = button.closest<HTMLElement>('[data-focus-scope]')
  if (!scope) return
  const own = () =>
    [...scope.querySelectorAll<HTMLElement>(`[data-list="${kind}"]`)].filter(
      (element) => element.closest('[data-focus-scope]') === scope,
    )
  const at = to ?? own().indexOf(button)
  requestAnimationFrame(() => {
    const list = own()
    const next =
      list[Math.min(at, list.length - 1)] ??
      scope.querySelector<HTMLElement>('[data-list-add], select, input')
    next?.focus()
  })
}

/** Whether an element scrolls, so that the keyboard has to be able to reach it. */
export function useScrolls(
  outer: RefObject<HTMLElement | null>,
  inner: RefObject<HTMLElement | null>,
): boolean {
  const [scrolls, setScrolls] = useState(false)
  useEffect(() => {
    const box = outer.current
    const content = inner.current
    if (!box || !content || typeof ResizeObserver !== 'function') return
    const measure = () =>
      setScrolls(box.scrollHeight > box.clientHeight || box.scrollWidth > box.clientWidth)
    const observer = new ResizeObserver(measure)
    observer.observe(box)
    observer.observe(content)
    measure()
    return () => observer.disconnect()
  }, [outer, inner])
  return scrolls
}
