// What the suggestions among the findings of table health say. Their texts are
// in the suggestions catalogue, so this is apart from tableHealthText, which
// table pages load at once.

import type { FindingView } from '../lib/api/tableHealth'
import { fill, type Messages } from '../lib/i18n'
import { suggestionTexts } from '../locales/suggestions'
import { fieldTypeLabel } from './field-modal/fieldTypeCatalog'
import { count, type FindingText } from './tableHealthText'

/** The words of a suggestion, or null for another finding. */
export function describeSuggestion(
  f: FindingView,
  t: Messages,
  locale: string,
): FindingText | null {
  const ev = (f.evidence ?? {}) as Record<string, unknown>
  const s = suggestionTexts[locale.startsWith('de') ? 'de' : 'en']
  const num = (v: unknown) => count(Number(v ?? 0), locale)
  if (f.kind.startsWith('page.')) {
    const titles: Record<string, string> = {
      task_tracker: s.pageTaskTracker,
      crm: s.pageCrm,
      inventory: s.pageInventory,
      time_series: s.pageTimeSeries,
      team_directory: s.pageTeamDirectory,
    }
    const tables = new Intl.ListFormat(locale).format((ev.tables as string[] | undefined) ?? [])
    return {
      title: titles[String(ev.template)] ?? String(ev.template),
      body: fill(s.pageBody, { tables }),
      points: [],
    }
  }
  if (f.kind !== 'field.type_candidate') return null
  return {
    title: s.fieldTypeTitle,
    body: fill(ev.values ? s.fieldTypeBodyValues : s.fieldTypeBody, {
      filled: num(ev.filled),
      records: num(ev.records),
      count: num(ev.values),
      type: fieldTypeLabel(String(ev.type), t),
    }),
    points: [],
  }
}
