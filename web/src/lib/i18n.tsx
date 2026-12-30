import { createContext, type ReactNode, useCallback, useContext, useEffect, useState } from 'react'
import {
  defaultLocale,
  isLocale,
  type Locale,
  loadedMessages,
  loadMessages,
  type Messages,
} from '../locales'
import { en } from '../locales/en'

export type { Locale, Messages }

const STORAGE_KEY = 'deskdb_locale'

// fill puts values into a message that carries {placeholders}. It leaves a
// placeholder alone when no value is given for it, so a missing entry shows.
export function fill(template: string, values: Record<string, string | number>): string {
  return template.replace(/\{(\w+)\}/g, (match, key: string) =>
    key in values ? String(values[key]) : match,
  )
}

// plural picks the form for a count by the locale's plural rules (Intl.PluralRules),
// so a language with more than one/other forms only needs its own keys. Give the
// forms the locale uses; a missing one falls back to "other".
export function plural<T>(
  locale: string,
  count: number,
  forms: { other: T; one?: T; zero?: T; two?: T; few?: T; many?: T },
): T {
  return forms[new Intl.PluralRules(locale).select(count)] ?? forms.other
}

// formatNumber writes a number with the locale's digits and separators.
export function formatNumber(locale: string, value: number, options?: Intl.NumberFormatOptions) {
  return new Intl.NumberFormat(locale, options).format(value)
}

// detectLocale is the stored choice, else the browser's language when there is
// a catalogue for it, else the default.
export function detectLocale(): Locale {
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (isLocale(stored)) return stored
  } catch {
    // Ignore storage failures.
  }
  if (typeof navigator !== 'undefined') {
    for (const language of navigator.languages?.length
      ? navigator.languages
      : [navigator.language]) {
      const base = language.toLowerCase().split('-')[0]
      if (isLocale(base)) return base
    }
  }
  return defaultLocale
}

// preloadLocale fetches the catalogue the app starts in, so that the first
// render is already in the right language. Call it before rendering.
export async function preloadLocale(): Promise<void> {
  const locale = detectLocale()
  await loadMessages(locale)
  // Numbers are written and read by the page's language from the first render.
  document.documentElement.lang = locale
}

interface I18nContextValue {
  locale: Locale
  // setLocale loads the catalogue first, then switches, so the screen never
  // flashes through English. It resolves to false, and changes nothing (not
  // the screen, not the stored choice), when the catalogue cannot be loaded.
  setLocale: (next: Locale) => Promise<boolean>
  t: Messages
}

const I18nContext = createContext<I18nContextValue | null>(null)

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => detectLocale())
  const [catalogue, setCatalogue] = useState<Messages>(() => loadedMessages(locale) ?? en)

  // A catalogue that is not in memory yet (the app was not preloaded, as in a
  // test) loads now; English shows until it arrives.
  useEffect(() => {
    let live = true
    loadMessages(locale)
      .then((messages) => {
        if (live) setCatalogue(messages)
      })
      .catch(() => {
        // The catalogue of the stored language cannot be fetched (a tab left
        // open across a deploy, no network). Fall back to the default
        // language as a whole, so that text, <html lang> and the date and
        // number formats agree. The stored choice stays for the next load.
        if (live) setLocaleState(defaultLocale)
      })
    return () => {
      live = false
    }
  }, [locale])

  useEffect(() => {
    document.documentElement.lang = locale
  }, [locale])

  const setLocale = useCallback(async (next: Locale): Promise<boolean> => {
    let messages: Messages
    try {
      messages = await loadMessages(next)
    } catch {
      return false
    }
    document.documentElement.lang = next
    // The choice is stored only once it has worked.
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // Ignore storage failures.
    }
    setCatalogue(messages)
    setLocaleState(next)
    return true
  }, [])

  return (
    <I18nContext.Provider value={{ locale, setLocale, t: catalogue }}>
      {children}
    </I18nContext.Provider>
  )
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext)
  if (!ctx) {
    throw new Error('useI18n must be used inside I18nProvider')
  }
  return ctx
}
