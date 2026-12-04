import { createContext, type ReactNode, useCallback, useContext, useEffect, useState } from 'react'

/**
 * Screen reader mode is a per-device preference, like the theme and the
 * language: the same person may use a screen reader on one device only, and
 * the choice has to apply before they sign in. It therefore lives in
 * localStorage and needs no server-side column.
 */
const STORAGE_KEY = 'screen-reader-mode'

function readStored(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'on'
  } catch {
    return false
  }
}

const OFFER_DISMISSED_KEY = 'screen-reader-offer-dismissed'

/**
 * Whether the page was opened with assistive technology that a page can detect
 * without asking: forced colours (Windows high contrast, which screen reader
 * users commonly turn on). A screen reader cannot be detected reliably, and
 * trying to would be a privacy leak, so the offer is a hint, never automatic.
 */
function detectAssistiveTechnology(): boolean {
  try {
    return window.matchMedia('(forced-colors: active)').matches
  } catch {
    return false
  }
}

function readOfferDismissed(): boolean {
  try {
    return localStorage.getItem(OFFER_DISMISSED_KEY) === 'yes'
  } catch {
    return false
  }
}

interface A11yContextValue {
  screenReaderMode: boolean
  setScreenReaderMode: (next: boolean) => void
  /** True when assistive technology was detected and the person has not answered yet. */
  offerScreenReaderMode: boolean
  dismissOffer: () => void
}

const A11yContext = createContext<A11yContextValue>({
  screenReaderMode: false,
  setScreenReaderMode: () => {},
  offerScreenReaderMode: false,
  dismissOffer: () => {},
})

export function A11yProvider({ children }: { children: ReactNode }) {
  const [screenReaderMode, setState] = useState<boolean>(() => readStored())
  const [dismissed, setDismissed] = useState<boolean>(() => readOfferDismissed())
  const [detected] = useState<boolean>(() => detectAssistiveTechnology())

  const dismissOffer = useCallback(() => {
    setDismissed(true)
    try {
      localStorage.setItem(OFFER_DISMISSED_KEY, 'yes')
    } catch {
      // Storage may be unavailable in private contexts.
    }
  }, [])

  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === STORAGE_KEY) setState(readStored())
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [])

  const setScreenReaderMode = useCallback((next: boolean) => {
    setState(next)
    try {
      if (next) localStorage.setItem(STORAGE_KEY, 'on')
      else localStorage.removeItem(STORAGE_KEY)
    } catch {
      // Storage may be unavailable in private contexts.
    }
  }, [])

  return (
    <A11yContext.Provider
      value={{
        screenReaderMode,
        setScreenReaderMode,
        offerScreenReaderMode: detected && !dismissed && !screenReaderMode,
        dismissOffer,
      }}
    >
      {children}
    </A11yContext.Provider>
  )
}

export function useA11y(): A11yContextValue {
  return useContext(A11yContext)
}
