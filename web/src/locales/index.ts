import { en, type Messages } from './en'

export type { Messages }

// The locale registry. Adding a language is one file next to this one
// (locales/<code>.ts exporting a Messages object) plus one line here; see
// docs/TRANSLATING.md. English is bundled because it is the default and the
// source of the keys. Every other catalogue is its own chunk, fetched when
// that language is chosen, so it never counts toward the first-load budget.
export const localeLoaders = {
  en: async (): Promise<Messages> => en,
  de: async (): Promise<Messages> => (await import('./de')).de,
} as const

export type Locale = keyof typeof localeLoaders

// The native name of each language, as the language switcher shows it.
export const localeNames: Record<Locale, string> = {
  en: 'English',
  de: 'Deutsch',
}

export const locales = Object.keys(localeLoaders) as Locale[]

export const defaultLocale: Locale = 'en'

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && Object.hasOwn(localeLoaders, value)
}

const loaded: Partial<Record<Locale, Messages>> = { en }

// loadedMessages returns a catalogue that is already in memory.
export function loadedMessages(locale: Locale): Messages | undefined {
  return loaded[locale]
}

// loadMessages fetches the catalogue of a locale once.
export async function loadMessages(locale: Locale): Promise<Messages> {
  const have = loaded[locale]
  if (have) return have
  const messages = await localeLoaders[locale]()
  loaded[locale] = messages
  return messages
}
