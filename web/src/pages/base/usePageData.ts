import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useRef } from 'react'
import { type Page, type PageData, pageKeys, postPageData } from '../../lib/api/pages'

/**
 * The data of a page's blocks: one request for all of them when the page opens
 * or a variable changes, and one for just the blocks that are refreshed.
 */
export function usePageData(page: Page | undefined, values: Record<string, unknown>) {
  const queryClient = useQueryClient()
  const pageId = page?.id ?? ''
  // Unset is sent as null, so that the server does not fill in the default of
  // a variable the viewer cleared.
  const variables = Object.fromEntries(
    (page?.document.variables ?? []).map(({ name }) => [name, values[name] ?? null]),
  )
  const queryKey = [...pageKeys.data(pageId), page?.version ?? 0, variables]
  // A refresh of single blocks is dropped when a newer read of them, or of the
  // whole page, started meanwhile: an older answer must not win.
  const reads = useRef({ all: 0, block: new Map<string, number>() })
  const query = useQuery({
    queryKey,
    queryFn: () => {
      reads.current.all++
      return postPageData(pageId, { variables })
    },
    enabled: Boolean(page?.document.blocks.length),
    // What was on screen stays while a changed variable is answered.
    placeholderData: (previous: PageData | undefined, last) =>
      last?.queryKey[1] === pageId ? previous : undefined,
  })

  const latest = useRef({ queryKey, variables, query })
  latest.current = { queryKey, variables, query }

  const refresh = useCallback(
    (blockIds: string[]) => {
      const { queryKey, variables, query } = latest.current
      // Further pages that a block loaded itself are read again too.
      void queryClient.invalidateQueries({ queryKey: [...pageKeys.more(pageId)] })
      const readAll = () =>
        void queryClient
          .cancelQueries({ queryKey, exact: true })
          .then(() => queryClient.refetchQueries({ queryKey, exact: true }))
      if (query.isFetching || !query.data) {
        readAll()
        return
      }
      const all = reads.current.all
      const mine = blockIds.map((id) => {
        const read = (reads.current.block.get(id) ?? 0) + 1
        reads.current.block.set(id, read)
        return [id, read] as const
      })
      postPageData(pageId, { variables, blocks: blockIds }).then((answer) => {
        if (reads.current.all !== all) return
        const fresh = Object.fromEntries(
          mine.flatMap(([id, read]) => {
            const result = answer.blocks[id]
            return result && reads.current.block.get(id) === read ? [[id, result]] : []
          }),
        )
        queryClient.setQueryData<PageData>(queryKey, (old) =>
          old ? { ...old, blocks: { ...old.blocks, ...fresh } } : old,
        )
      }, readAll)
    },
    [pageId, queryClient],
  )

  return { query, refresh }
}
