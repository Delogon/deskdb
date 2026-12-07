import type { VirtualItem } from '@tanstack/react-virtual'
import { type RefObject, useEffect, useLayoutEffect, useRef } from 'react'

interface GridScrollOptions {
  scrollRef: RefObject<HTMLElement | null>
  initialScroll?: { left: number; top: number }
  hasMore: boolean
  loadingMore: boolean
  onLoadMore?: () => void
  lastVirtualRow: VirtualItem | undefined
  itemCount: number
  totalHeight: number
}

/** Restores the saved scroll position and asks for the next page near the bottom. */
export function useGridScroll({
  scrollRef,
  initialScroll,
  hasMore,
  loadingMore,
  onLoadMore,
  lastVirtualRow,
  itemCount,
  totalHeight,
}: GridScrollOptions) {
  const pendingScroll = useRef(initialScroll)

  // Trigger loading the next page when the user scrolls near the bottom.
  useEffect(() => {
    if (!lastVirtualRow || !hasMore || loadingMore || !onLoadMore) return
    if (lastVirtualRow.index >= itemCount - 15) {
      onLoadMore()
    }
  }, [lastVirtualRow, hasMore, loadingMore, onLoadMore, itemCount])

  // biome-ignore lint/correctness/useExhaustiveDependencies: scrollRef is a ref; the effect follows the content height
  useLayoutEffect(() => {
    const target = pendingScroll.current
    const scroller = scrollRef.current
    if (!target || !scroller) return
    scroller.scrollTo(target.left, Math.min(target.top, totalHeight))
    if (scroller.scrollTop >= target.top - 1 || !hasMore) {
      pendingScroll.current = undefined
    } else if (!loadingMore) {
      onLoadMore?.()
    }
  }, [totalHeight, hasMore, loadingMore, onLoadMore])

  return pendingScroll
}
