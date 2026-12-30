// Both languages of the texts of suggestions, picked by the chosen locale.
// Only components that are loaded on demand import this.
import { useI18n } from '../../lib/i18n'
import type { Locale } from '..'
import { de } from './de'
import { en, type SuggestionMessages } from './en'

export type { SuggestionMessages }

const catalogues: Record<Locale, SuggestionMessages> = { en, de }

export function useSuggestionText(): SuggestionMessages {
  return catalogues[useI18n().locale]
}
