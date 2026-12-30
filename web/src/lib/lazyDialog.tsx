import { type ComponentType, createElement, lazy, Suspense, useRef } from 'react'

/**
 * A dialog that is loaded when first opened, for one that is rarely wanted on
 * a route whose first load has a budget. Once opened it stays mounted, so that
 * closing it gives the focus back.
 */
export function lazyDialog<P extends { open: boolean }>(load: () => Promise<ComponentType<P>>) {
  const Dialog = lazy(async () => ({ default: await load() }))
  // biome-ignore lint/correctness/noComponentHookFactories: called once per dialog, at module level
  return function LazyDialog(props: P) {
    const used = useRef(false)
    if (props.open) used.current = true
    if (!used.current) return null
    return <Suspense fallback={null}>{createElement(Dialog as ComponentType<P>, props)}</Suspense>
  }
}
