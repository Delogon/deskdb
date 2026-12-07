import { useCallback, useRef, useState } from 'react'

/** The text of the polite live region and the function that sets it. */
export function useAnnouncer() {
  const [announcement, setAnnouncement] = useState('')
  // A repeated message is not announced again unless the region changes, so
  // alternate an invisible suffix.
  const announceTick = useRef(false)
  const announce = useCallback((message: string) => {
    announceTick.current = !announceTick.current
    setAnnouncement(announceTick.current ? message : `${message}\u00a0`)
  }, [])
  return { announcement, announce }
}
