import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef } from 'react'
import { type Page, type PageData, pageKeys } from '../../lib/api/pages'
import { useBaseOverview } from '../../lib/api/queries'
import { useRealtimeClient } from '../../lib/realtime-context'

/** How long changes are gathered before the blocks they touch are read again. */
export const REFRESH_DELAY = 400

/**
 * The values of every property of this name, however deep. A longer name that
 * ends in it counts too: linesTableId names a table like tableId.
 */
function valuesOf(value: unknown, name: 'tableId' | 'viewId', out: string[] = []): string[] {
  const ending = name.charAt(0).toUpperCase() + name.slice(1)
  if (value && typeof value === 'object') {
    for (const [key, item] of Object.entries(value)) {
      if ((key === name || key.endsWith(ending)) && typeof item === 'string') out.push(item)
      else valuesOf(item, name, out)
    }
  }
  return out
}

/**
 * Follows the page and the tables its data blocks read: a changed table reads
 * those blocks again, and a changed page is read again as a whole.
 */
export function usePageRealtime(
  baseId: string,
  page: Page | undefined,
  data: PageData | undefined,
  refresh: (blockIds: string[]) => void,
) {
  const client = useRealtimeClient()
  const queryClient = useQueryClient()
  const pageId = page?.id
  const blocks = page?.document.blocks ?? []
  // A block that embeds a view names no table; the base knows the view's.
  const overview = useBaseOverview(
    blocks.some((block) => valuesOf(block.props, 'viewId').length) ? baseId : undefined,
  )

  const byTable = new Map<string, string[]>()
  for (const block of blocks) {
    const views = valuesOf(block.props, 'viewId')
    const tables = new Set([
      ...valuesOf(block.props, 'tableId'),
      ...valuesOf(data?.blocks[block.id], 'tableId'),
      ...(overview.data?.tables ?? []).flatMap((table) =>
        table.views?.some((view) => views.includes(view.id)) ? [table.id] : [],
      ),
    ])
    for (const table of tables) byTable.set(table, [...(byTable.get(table) ?? []), block.id])
  }
  const signature = [...byTable.keys()].sort().join('\n')

  const latest = useRef({ byTable, data, refresh })
  latest.current = { byTable, data, refresh }

  useEffect(() => {
    if (!client || !pageId) return
    return client.follow('base', baseId, (message) => {
      if (message.type !== 'event' || message.name !== 'page.changed') return
      const changed = (message.payload as { pageId?: string } | undefined)?.pageId
      if (changed && changed !== pageId) return
      void queryClient.invalidateQueries({ queryKey: pageKeys.page(pageId) })
      void queryClient.invalidateQueries({ queryKey: pageKeys.data(pageId) })
    })
  }, [client, baseId, pageId, queryClient])

  useEffect(() => {
    if (!client || !pageId || !signature) return
    const dirty = new Set<string>()
    let timer: ReturnType<typeof setTimeout> | undefined
    const flush = () => {
      timer = undefined
      const { data, refresh } = latest.current
      // Blocks without data of their own, such as a list of links, are not asked for.
      const ids = [...dirty].filter((id) => !data || data.blocks[id])
      dirty.clear()
      if (ids.length) refresh(ids)
    }
    const stops = signature.split('\n').map((tableId) =>
      client.follow('table', tableId, (message) => {
        const changed =
          message.type === 'subscribed' ||
          (message.type === 'event' &&
            ['records.changed', 'schema.changed', 'views.changed'].includes(message.name ?? ''))
        if (!changed) return
        // A retyped or removed field is reported with the page.
        if (message.name === 'schema.changed') {
          void queryClient.invalidateQueries({ queryKey: pageKeys.page(pageId) })
        }
        for (const id of latest.current.byTable.get(tableId) ?? []) dirty.add(id)
        // Not restarted by later changes, so a busy table is still read.
        timer ??= setTimeout(flush, REFRESH_DELAY)
      }),
    )
    return () => {
      clearTimeout(timer)
      for (const stop of stops) stop()
    }
  }, [client, pageId, signature, queryClient])
}
