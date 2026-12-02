import { type ReactNode, useLayoutEffect, useRef } from 'react'
import type { ScrollPosition } from '../lib/viewLocation'

interface ViewScrollerProps {
  name: string
  children: ReactNode
  initialScroll?: ScrollPosition
  onScroll: (position: ScrollPosition) => void
  hasMore?: boolean
  loadingMore?: boolean
  onLoadMore?: () => void
}

export function ViewScroller({
  name,
  children,
  initialScroll,
  onScroll,
  hasMore,
  loadingMore,
  onLoadMore,
}: ViewScrollerProps) {
  const scroller = useRef<HTMLElement>(null)
  const pending = useRef(initialScroll)
  useLayoutEffect(() => {
    const element = scroller.current
    const position = pending.current
    if (!element || !position) return
    element.scrollTo(position.left, position.top)
    if (element.scrollTop >= position.top - 1 || !hasMore) pending.current = undefined
    else if (!loadingMore) onLoadMore?.()
  }, [hasMore, loadingMore, onLoadMore])

  return (
    <section
      ref={scroller}
      aria-label={name}
      // biome-ignore lint/a11y/noNoninteractiveTabindex: Keyboard users need to scroll the view itself.
      tabIndex={0}
      className="min-h-0 flex-1 overflow-auto"
      onScroll={(event) => {
        if (pending.current) return
        const { scrollLeft: left, scrollTop: top } = event.currentTarget
        onScroll({ left, top })
      }}
    >
      {children}
    </section>
  )
}
