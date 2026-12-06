import { useEffect, useState } from 'react'
import type { BaseSearch } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'

// M7-D09: in a large table, search finds whole words and word beginnings
// instead of any part of a word. A person is told once.

const seenKey = 'deskdb.hint.searchWords'

function alreadySeen(): boolean {
  try {
    return window.localStorage.getItem(seenKey) === '1'
  } catch {
    return false
  }
}

function markSeen() {
  try {
    window.localStorage.setItem(seenKey, '1')
  } catch {
    // Storage is unavailable: the hint comes again next time.
  }
}

/**
 * The one-line hint under a search whose answer says "words". It shows the
 * first time on this browser and, once shown, as long as it stays mounted.
 */
export function SearchMatchingHint({ matching }: { matching?: string }) {
  const { t } = useI18n()
  const [shown, setShown] = useState(false)
  useEffect(() => {
    if (matching === 'words' && !shown && !alreadySeen()) {
      markSeen()
      setShown(true)
    }
  }, [matching, shown])
  if (!shown) return null
  return (
    <p role="status" className="px-3 py-1 text-xs text-[var(--db-text-muted)]">
      {t.searchWordsHint}
    </p>
  )
}

/** What the answers of a base search say beyond the hits. */
export function SearchNotes({ search }: { search: BaseSearch }) {
  const { t } = useI18n()
  return (
    <>
      <li>
        <SearchMatchingHint matching={search.matching} />
      </li>
      {search.notSearched.map((skipped) => (
        <li key={skipped.tableId} className="px-3 py-1 text-xs text-[var(--db-text-muted)]">
          {fill(
            skipped.reason === 'index_building'
              ? t.searchNotSearchedBuilding
              : t.searchNotSearchedNoIndex,
            { table: skipped.tableName },
          )}
        </li>
      ))}
    </>
  )
}
