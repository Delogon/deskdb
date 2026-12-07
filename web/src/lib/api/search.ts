import { useInfiniteQuery } from '@tanstack/react-query'
import { useDebouncedValue } from '../useDebouncedValue'
import { unwrap } from './errors'
import { type SearchPage, type SearchResult, type SearchSkipped, searchBase } from './generated'
import { keys } from './keys'

/** How long typing must pause before the base is searched for what was typed. */
const searchPauseMs = 200

/** What a base search found for a text, and how to ask for more. */
export interface BaseSearch {
  baseId: string
  /** The text the results are for: what was typed, trimmed and settled. */
  term: string
  hits: SearchResult[]
  /** Nothing has come back yet for the text. */
  pending: boolean
  /** The next page is on its way. */
  loadingMore: boolean
  /** The server could not answer, and nothing is shown for the text. */
  failed: boolean
  hasMore: boolean
  /** "words" when a large table was searched by whole words and word beginnings. */
  matching?: string
  /** Why a hybrid search answered with text results only (M7-D16). */
  notice?: string
  /** Large tables the results leave out, with the reason. */
  notSearched: SearchSkipped[]
  loadMore: () => void
  retry: () => void
}

/** A table that was not searched is listed once, however many pages say so. */
function uniqueSkipped(list: SearchSkipped[]): SearchSkipped[] {
  const seen = new Set<string>()
  return list.filter((item) => !seen.has(item.tableId) && seen.add(item.tableId))
}

/**
 * Searches a base for records and for table, view and field names, a page at
 * a time. Nothing is asked while the text is empty, and one request is made
 * per burst of typing. The result is undefined without a base.
 */
export function useBaseSearch(
  baseId: string | undefined,
  text: string,
  mode: 'text' | 'meaning' | 'hybrid' = 'text', // M7-D16
): BaseSearch | undefined {
  const typed = text.trim()
  const term = useDebouncedValue(typed, searchPauseMs)
  const search = useInfiniteQuery({
    queryKey: [...keys.search(baseId ?? ''), term, mode],
    queryFn: ({ pageParam }) =>
      unwrap(
        searchBase({
          path: { baseId: baseId ?? '' },
          query: {
            q: term,
            cursor: pageParam || undefined,
            mode: mode === 'text' ? undefined : mode,
          },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last: SearchPage) => last.nextCursor || undefined,
    enabled: Boolean(baseId && term),
    retry: false,
  })
  if (!baseId) return undefined
  return {
    baseId,
    term,
    hits: search.data?.pages.flatMap((page) => page.results ?? []) ?? [],
    // While the text settles, the results are still those of the text before.
    pending: search.isPending || term !== typed,
    loadingMore: search.isFetchingNextPage,
    failed: search.isError,
    hasMore: Boolean(search.hasNextPage),
    matching: search.data?.pages.some((page) => page.matching === 'words') ? 'words' : undefined,
    notice: search.data?.pages.find((page) => page.notice)?.notice,
    notSearched: uniqueSkipped(search.data?.pages.flatMap((page) => page.notSearched ?? []) ?? []),
    loadMore: () => {
      void search.fetchNextPage()
    },
    retry: () => {
      void search.refetch()
    },
  }
}
