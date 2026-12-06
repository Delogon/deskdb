// M6-A10: filters and formulas from a sentence. A suggestion is only ever
// shown; applying or saving it is the person's step.
import { useEffect, useState } from 'react'
import { unwrap } from './errors'
import {
  type FilterSuggestion,
  type FormulaSuggestion,
  previewTableAi,
  type SuggestionNotice,
  suggestFilter,
  suggestFormula,
} from './generated'

export type { FilterSuggestion, FormulaSuggestion, SuggestionNotice }

export type AiFeature = 'filter' | 'formula'

/** What the feature would send, or null while unknown or when AI is not available here. */
export function useAiNotice(tableId: string | undefined, feature: AiFeature) {
  const [notice, setNotice] = useState<SuggestionNotice | null>(null)
  useEffect(() => {
    setNotice(null)
    if (!tableId) return
    let current = true
    unwrap(previewTableAi({ path: { tableId }, query: { feature } }))
      .then((answer) => {
        // AI is off, not set up, not opted in or over budget: the entry point stays hidden.
        if (current && answer.available) setNotice(answer)
      })
      .catch(() => {
        // No read access to the table or a network error: the entry point stays hidden too.
      })
    return () => {
      current = false
    }
  }, [tableId, feature])
  return notice
}

export const askForFilter = (tableId: string, sentence: string) =>
  unwrap(suggestFilter({ path: { tableId }, body: { sentence } }))

export const askForFormula = (tableId: string, description: string, fieldId?: string) =>
  unwrap(suggestFormula({ path: { tableId }, body: { description, fieldId } }))

const seenKey = (workspaceId: string) => `deskdb.ai.notice.${workspaceId}`

/** True when the person confirmed exactly this notice for the workspace. */
export function noticeSeen(notice: SuggestionNotice): boolean {
  try {
    return localStorage.getItem(seenKey(notice.workspaceId)) === JSON.stringify(notice.sends)
  } catch {
    return false
  }
}

export function rememberNotice(notice: SuggestionNotice) {
  try {
    localStorage.setItem(seenKey(notice.workspaceId), JSON.stringify(notice.sends))
  } catch {
    // Private mode: the notice shows again next time.
  }
}
