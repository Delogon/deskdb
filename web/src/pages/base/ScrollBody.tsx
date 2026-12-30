// The card of a block that keeps its height and scrolls inside.
import { type ReactNode, useEffect, useState } from 'react'
import { focusRing } from '../../components/ui'

/**
 * Whether a box scrolls its content. A region that scrolls must be reachable by
 * keyboard, and one that does not should not be a stop on the way.
 */
export function useScrolls() {
  const [box, setBox] = useState<HTMLElement | null>(null)
  const [content, setContent] = useState<HTMLElement | null>(null)
  const [scrolls, setScrolls] = useState(false)
  useEffect(() => {
    if (!box || !content || typeof ResizeObserver !== 'function') return
    const measure = () =>
      setScrolls(box.scrollHeight > box.clientHeight || box.scrollWidth > box.clientWidth)
    const observer = new ResizeObserver(measure)
    observer.observe(box)
    observer.observe(content)
    measure()
    return () => observer.disconnect()
  }, [box, content])
  return { box: setBox, content: setContent, scrolls }
}

export function ScrollBody({ children }: { children: ReactNode }) {
  const scroll = useScrolls()
  return (
    // At least the block's h rows (--height, set by the host), also on a phone.
    <div className="relative min-h-[var(--height)] flex-1">
      <div
        ref={scroll.box}
        tabIndex={scroll.scrolls ? 0 : undefined}
        className={`absolute inset-0 overflow-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3 ${focusRing}`}
      >
        <div ref={scroll.content}>{children}</div>
      </div>
    </div>
  )
}
