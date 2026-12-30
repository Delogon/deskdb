// Both languages of the texts of the suggestions, picked by the chosen locale.
// A catalogue of its own that only lazily loaded screens import, because the
// main catalogues are part of the first load (docs/TRANSLATING.md).
import { useI18n } from '../../lib/i18n'
import type { Locale } from '..'
import { de } from './de'
import { en, type SuggestionMessages } from './en'

export type { SuggestionMessages }

const catalogues: Record<Locale, SuggestionMessages> = { en, de }

export function useSuggestionText(): SuggestionMessages {
  return catalogues[useI18n().locale]
}
