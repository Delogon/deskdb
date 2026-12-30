// The data of a page that is being edited: the blocks as they are on screen,
// saved or not. Only what changed is asked for.
import { useQuery } from '@tanstack/react-query'
import { useCallback, useRef } from 'react'
import {
  type BlockResult,
  type PageData,
  type PageDocument,
  pageKeys,
  postPageData,
} from '../../../lib/api/pages'
import { coerceVariable } from '../pageVariables'

interface Answered {
  key: string
  /** The variables the answers are for. */
  shared: string
  /** What each answered block was, by id. */
  of: Record<string, string>
  data: PageData
}

export function useDraftData(
  pageId: string,
  document: PageDocument,
  values: Record<string, unknown>,
  /** The kinds of block that have data. */
  withData: ReadonlySet<string>,
) {
  const variables = Object.fromEntries(
    (document.variables ?? []).map(({ name, type }) => [
      name,
      coerceVariable(type, values[name]) ?? null,
    ]),
  )
  const wanted = document.blocks
    .filter((block) => withData.has(block.type))
    .map(({ id, type, props }) => [id, JSON.stringify([type, props])] as const)
    .sort(([a], [b]) => (a < b ? -1 : 1))
  const shared = JSON.stringify([document.variables, variables])
  const key = JSON.stringify([shared, wanted])
  const last = useRef<Answered | null>(null)
  const query = useQuery({
    queryKey: [...pageKeys.data(pageId), 'draft', key],
    queryFn: async () => {
      const before = last.current
      const kept = before && before.key !== key && before.shared === shared ? before : undefined
      const asked = wanted.filter(([id, content]) => kept?.of[id] !== content).map(([id]) => id)
      const answer: PageData = asked.length
        ? await postPageData(pageId, { variables, document, blocks: asked })
        : { blocks: {} }
      const answered: Answered = {
        key,
        shared,
        of: Object.fromEntries(wanted),
        data: { ...answer, blocks: { ...kept?.data.blocks, ...answer.blocks } },
      }
      last.current = answered
      return answered
    },
    enabled: wanted.length > 0,
    placeholderData: (previous: Answered | undefined) => previous,
  })

  const { refetch } = query
  const refresh = useCallback(() => {
    last.current = null
    void refetch()
  }, [refetch])
  const contents = new Map(wanted)
  return {
    /** The answer for a block as it is now; none while it is read again. */
    resultOf: (id: string): BlockResult | undefined => {
      const answered = query.data
      return answered && answered.of[id] === contents.get(id) ? answered.data.blocks[id] : undefined
    },
    data: query.data?.data,
    failed: query.isError,
    refresh,
  }
}
