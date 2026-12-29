// The card of a block that keeps its height and scrolls inside.
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { focusRing } from '../../components/ui'

export function ScrollBody({ children }: { children: ReactNode }) {
  const outer = useRef<HTMLDivElement>(null)
  const inner = useRef<HTMLDivElement>(null)
  // A region that scrolls must be reachable by keyboard, and one that does not
  // should not be a stop on the way.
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
  }, [])
  return (
    // At least the block's h rows (--height, set by the host), also on a phone.
    <div className="relative min-h-[var(--height)] flex-1">
      <div
        ref={outer}
        tabIndex={scrolls ? 0 : undefined}
        className={`absolute inset-0 overflow-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3 ${focusRing}`}
      >
        <div ref={inner}>{children}</div>
      </div>
    </div>
  )
}
