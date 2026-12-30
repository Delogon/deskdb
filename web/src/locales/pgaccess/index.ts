// Both languages of the Postgres access screens, picked by the chosen locale.
// Only lazily loaded screens import this.
import { useI18n } from '../../lib/i18n'
import type { Locale } from '..'
import { de } from './de'
import { en, type PgMessages } from './en'

export type { PgMessages }

const catalogues: Record<Locale, PgMessages> = { en, de }

export function usePgText(): PgMessages {
  return catalogues[useI18n().locale]
}
