// The list of a base's pages, and what changes it. Only lazy modules import
// this, so that it stays out of the first load of a base.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useRealtimeClient } from '../realtime-context'
import { unwrap, unwrapEmpty } from './errors'
import {
  type PageSummary,
  createPage as requestCreate,
  listPages as requestList,
  reorderPages as requestOrder,
  updatePage as requestUpdate,
} from './generated'
import { pageKeys } from './pages'
import { useSession } from './queries'

export type { PageSummary }
export type PageAccess = PageSummary['access']
export type PageRole = 'editor' | 'commenter' | 'viewer'

const listKey = (baseId: string) => ['page-list', baseId] as const

/**
 * The pages of a base that the person sees, in order, followed live. With
 * `problems`, people who may change pages also get what no longer fits.
 */
export function usePageList(baseId: string, problems = false) {
  const queryClient = useQueryClient()
  const client = useRealtimeClient()
  const userId = useSession().session?.user.id

  useEffect(() => {
    if (!client) return
    const reread = () => void queryClient.invalidateQueries({ queryKey: listKey(baseId) })
    const stops = [
      client.follow('base', baseId, (message) => {
        if (message.type === 'subscribed') reread()
        else if (message.type === 'event' && message.name === 'page.changed') reread()
      }),
      // A draft is announced to its creator alone.
      ...(userId
        ? [
            client.follow('user', userId, (message) => {
              if (message.type !== 'event' || message.name !== 'page.changed') return
              if ((message.payload as { baseId?: string } | undefined)?.baseId === baseId) reread()
            }),
          ]
        : []),
    ]
    return () => {
      for (const stop of stops) stop()
    }
  }, [client, baseId, userId, queryClient])

  return useQuery({
    queryKey: [...listKey(baseId), problems],
    queryFn: async () =>
      (await unwrap(requestList({ path: { baseId }, query: { problems } }))).pages,
  })
}

/** Creates a draft with its name as a heading. */
export function useCreatePage(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (name: string) =>
      unwrap(
        requestCreate({
          path: { baseId },
          body: {
            name,
            access: 'draft',
            document: {
              version: 1,
              blocks: [
                { id: 'b1', type: 'heading', x: 0, y: 0, w: 12, h: 1, props: { text: name } },
              ],
            },
          },
        }),
      ),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: listKey(baseId) }),
  })
}

/** Sets the order of the pages; the ids name every page the person sees. */
export function useReorderPages(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (ids: string[]) => unwrapEmpty(requestOrder({ path: { baseId }, body: { ids } })),
    onMutate: async (ids) => {
      await queryClient.cancelQueries({ queryKey: listKey(baseId) })
      queryClient.setQueriesData<PageSummary[]>({ queryKey: listKey(baseId) }, (pages) =>
        pages?.toSorted((a, b) => ids.indexOf(a.id) - ids.indexOf(b.id)),
      )
    },
    onSettled: () => void queryClient.invalidateQueries({ queryKey: listKey(baseId) }),
  })
}

/** Changes who sees a page. */
export function usePageAccess(baseId: string, pageId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (body: { access: PageAccess; roles?: PageRole[] }) =>
      unwrap(requestUpdate({ path: { pageId }, body })),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: pageKeys.page(pageId) }),
        queryClient.invalidateQueries({ queryKey: listKey(baseId) }),
      ]),
  })
}
