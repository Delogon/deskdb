// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as pages from '../../lib/api/pages'
import type { RealtimeMessage } from '../../lib/realtime'
import { usePageData } from './usePageData'
import { usePageRealtime } from './usePageRealtime'

const listeners = new Map<string, (message: RealtimeMessage) => void>()
const client = {
  follow: (resource: string, id: string, listener: (message: RealtimeMessage) => void) => {
    listeners.set(`${resource}:${id}`, listener)
    return () => listeners.delete(`${resource}:${id}`)
  },
}
vi.mock('../../lib/realtime-context', () => ({ useRealtimeClient: () => client }))
vi.mock('../../lib/api/queries', () => ({ useBaseOverview: () => ({ data: undefined }) }))
vi.mock('../../lib/api/pages', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../lib/api/pages')>()),
  postPageData: vi.fn(),
}))

const post = vi.mocked(pages.postPageData)

const page = {
  id: 'p1',
  baseId: 'b1',
  version: 1,
  document: {
    version: 1,
    blocks: [
      { id: 'a', type: 'list', x: 0, y: 0, w: 6, h: 2, props: { tableId: 't1' } },
      { id: 'b', type: 'list', x: 6, y: 0, w: 6, h: 2, props: { tableId: 't2' } },
    ],
  },
} as unknown as pages.Page

beforeEach(() => {
  post.mockReset()
  post.mockImplementation(async (_, { blocks }) => ({
    blocks: blocks
      ? Object.fromEntries(blocks.map((id) => [id, { ok: true, n: 2 }]))
      : { a: { ok: true, n: 1 }, b: { ok: true, n: 1 } },
  }))
})

const changed = (table: string): RealtimeMessage => ({
  type: 'event',
  resource: 'table',
  id: table,
  name: 'records.changed',
})

describe('page data', () => {
  it('reads again, once, only the blocks of a table that changed', async () => {
    const queryClient = new QueryClient()
    const { result } = renderHook(
      () => {
        const data = usePageData(page, {})
        usePageRealtime('b1', page, data.query.data, data.refresh)
        return data
      },
      {
        wrapper: ({ children }: { children: ReactNode }) => (
          <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
        ),
      },
    )
    await waitFor(() => expect(result.current.query.data?.blocks.a).toBeTruthy())
    expect(post).toHaveBeenCalledTimes(1)

    act(() => {
      listeners.get('table:t2')?.(changed('t2'))
      listeners.get('table:t2')?.(changed('t2'))
    })
    await waitFor(() => expect(result.current.query.data?.blocks.b).toEqual({ ok: true, n: 2 }))
    expect(result.current.query.data?.blocks.a).toEqual({ ok: true, n: 1 })
    expect(post).toHaveBeenCalledTimes(2)
    expect(post).toHaveBeenLastCalledWith('p1', { variables: {}, blocks: ['b'] })
  })

  it('follows every table that a block names', async () => {
    const lines = { tableId: 't1', linesTableId: 't3', itemsTableId: 't4' }
    const totals = {
      ...page,
      document: {
        version: 1,
        blocks: [{ id: 'a', type: 'totals', x: 0, y: 0, w: 6, h: 2, props: lines }],
      },
    } as unknown as pages.Page
    listeners.clear()
    const refresh = vi.fn()
    renderHook(() => usePageRealtime('b1', totals, undefined, refresh), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>
      ),
    })
    expect([...listeners.keys()].sort()).toEqual(['base:b1', 'table:t1', 'table:t3', 'table:t4'])
    act(() => listeners.get('table:t4')?.(changed('t4')))
    await waitFor(() => expect(refresh).toHaveBeenCalledWith(['a']))
  })
})
