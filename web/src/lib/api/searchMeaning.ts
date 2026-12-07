// Search by meaning: the modes of the base search and "Similar records" (M7-D16).
import { useQuery } from '@tanstack/react-query'
import { useCallback, useState } from 'react'
import { unwrap } from './errors'
import { getSearchModes, getSimilarRecords } from './generated'

export type SearchMode = 'text' | 'meaning' | 'hybrid'

const modeKey = (userId: string) => `deskdb.searchMode.${userId}`

/** Which searches the caller has in a base. Text is always among them. */
export function useSearchModes(baseId: string | undefined) {
  return useQuery({
    queryKey: ['search-modes', baseId ?? ''],
    enabled: Boolean(baseId),
    queryFn: async () => unwrap(getSearchModes({ path: { baseId: baseId ?? '' } })),
    staleTime: 60_000,
  })
}

/** The records most like one, from its own vectors (no provider is asked). */
export function useSimilarRecords(tableId: string | undefined, recordId: string | undefined) {
  return useQuery({
    queryKey: ['similar-records', tableId ?? '', recordId ?? ''],
    enabled: Boolean(tableId && recordId),
    queryFn: async () =>
      unwrap(
        getSimilarRecords({
          path: { tableId: tableId ?? '', recordId: recordId ?? '' },
          query: { limit: 8 },
        }),
      ),
    staleTime: 30_000,
    retry: false,
  })
}

function readMode(userId: string | undefined): SearchMode {
  if (!userId) return 'text'
  try {
    const value = window.localStorage.getItem(modeKey(userId))
    return value === 'meaning' || value === 'hybrid' ? value : 'text'
  } catch {
    return 'text'
  }
}

/**
 * The search mode the person chose, remembered per person in this browser. A
 * choice the base does not offer (no vectors, or no permission) counts as
 * text, without forgetting it.
 */
export function useSearchMode(
  userId: string | undefined,
  available: readonly string[] | null | undefined,
): [SearchMode, (mode: SearchMode) => void] {
  const [chosen, setChosen] = useState<SearchMode>(() => readMode(userId))
  const choose = useCallback(
    (mode: SearchMode) => {
      setChosen(mode)
      if (!userId) return
      try {
        window.localStorage.setItem(modeKey(userId), mode)
      } catch {
        // Storage is unavailable: the choice holds until the page is closed.
      }
    },
    [userId],
  )
  const mode = chosen !== 'text' && available?.includes(chosen) ? chosen : 'text'
  return [mode, choose]
}
