// Names on a phone: rows and cards wrap them, and the grid of a list gives the
// title column the width of the block.
import { useCallback, useRef, useState } from 'react'

/** Card titles and field names of a gallery, on two lines instead of cut. */
export const wrapCards =
  '[&_article_button]:line-clamp-2 [&_article_button]:whitespace-normal [&_article_button]:break-words [&_dt]:line-clamp-2 [&_dt]:whitespace-normal [&_dt]:break-words'

/** The rows of a list view on a narrow screen. */
export const wrapRows =
  'max-md:[&_article_button]:whitespace-normal max-md:[&_article_button]:break-words max-md:[&_dt]:whitespace-normal'

/** Below this width the other columns would leave the title little room. */
const NARROW = 500
/** The grid's column of row numbers (GUTTER_WIDTH), and the block's border. */
const BESIDE = 78

/** A ref for what holds the grid, and the title column's width when it is narrow. */
export function useTitleRoom() {
  const [width, setWidth] = useState<number>()
  const observer = useRef<ResizeObserver | null>(null)
  const ref = useCallback((element: HTMLElement | null) => {
    observer.current?.disconnect()
    observer.current = null
    if (!element || typeof ResizeObserver !== 'function') return
    const measure = () => {
      const room = element.clientWidth
      setWidth(room > BESIDE && room < NARROW ? room - BESIDE : undefined)
    }
    observer.current = new ResizeObserver(measure)
    observer.current.observe(element)
    measure()
  }, [])
  return [ref, width] as const
}
