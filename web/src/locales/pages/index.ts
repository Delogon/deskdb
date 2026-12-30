// Both languages of the texts of pages, picked by the chosen locale. Only the
// page screens, which are loaded on demand, import this.
import { useI18n } from '../../lib/i18n'
import type { Locale } from '..'
import { de } from './de'
import { en, type PageMessages } from './en'

export type { PageMessages }

const catalogues: Record<Locale, PageMessages> = { en, de }

export function usePageText(): PageMessages {
  return catalogues[useI18n().locale]
}
