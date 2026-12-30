// Both languages of the texts of suggestions, picked by the chosen locale. Only
// screens that are loaded on demand import this.
import { useI18n } from '../../lib/i18n'
import type { Locale } from '..'
import { de } from './de'
import { en, type SuggestionMessages } from './en'

export type { SuggestionMessages }

export const suggestionTexts: Record<Locale, SuggestionMessages> = { en, de }

export function useSuggestionText(): SuggestionMessages {
  return suggestionTexts[useI18n().locale]
}
