import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, expect, it, vi } from 'vitest'
import type { Listener } from '../realtime'
import { RealtimeProvider, useTableRealtime } from '../realtime-context'
import { useTree } from '../useTree'
import type { AggregateQuery } from './generated'
import { invalidateTableData, keys } from './keys'
import { linkSearchOptions } from './linkPicker'
import { aggregateOptions, graphOptions, networkStartOptions } from './viewData'

const sdk = vi.hoisted(() => ({
  aggregateRecords: vi.fn(),
  queryRecords: vi.fn(),
  traverseBase: vi.fn(),
}))
const follow = vi.hoisted(() => vi.fn())

vi.mock('./generated', async (original) => ({
  ...(await original<typeof import('./generated')>()),
  ...sdk,
}))
vi.mock('../realtime', () => ({
  Realtime: class {
    follow = follow
    stop() {}
  },
}))

const ok = (data: unknown) => ({
  data,
  response: { ok: true, status: 200 },
  request: { method: 'POST' },
})

beforeEach(() => {
  sdk.aggregateRecords.mockReset().mockResolvedValue(ok({ groups: [] }))
  sdk.queryRecords.mockReset().mockResolvedValue(ok({ records: [{ id: 'r1', values: {} }] }))
  sdk.traverseBase.mockReset().mockResolvedValue(ok({ nodes: [], edges: [] }))
  follow.mockReset().mockReturnValue(vi.fn())
})

function setup() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: 15_000 } } })
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>
      <RealtimeProvider enabled>{children}</RealtimeProvider>
    </QueryClientProvider>
  )
  return { queryClient, wrapper }
}

const aggregate: AggregateQuery = { metrics: [{ operator: 'count' }] }

it('fetches a chart again when records of its table are written', async () => {
  const { queryClient, wrapper } = setup()
  renderHook(() => useQuery(aggregateOptions('t1', aggregate)), { wrapper })
  await waitFor(() => expect(sdk.aggregateRecords).toHaveBeenCalledTimes(1))

  await act(() => invalidateTableData(queryClient, 't2'))
  expect(sdk.aggregateRecords).toHaveBeenCalledTimes(1)
  await act(() => invalidateTableData(queryClient, 't1'))
  await waitFor(() => expect(sdk.aggregateRecords).toHaveBeenCalledTimes(2))
})

it('fetches a chart, a network and a record finder again on a live change of the table', async () => {
  const { wrapper } = setup()
  renderHook(
    () => {
      useTableRealtime('t1')
      useQuery(aggregateOptions('t1', aggregate))
      useQuery(networkStartOptions({ tableId: 't1', search: 'a', primaryId: 'f' }))
      useQuery(graphOptions('b1', 't1', { mode: 'neighbours', tableId: 't1', start: ['r1'] }))
      useQuery(linkSearchOptions({ tableId: 't1', fieldId: 'f', query: 'a', limit: 10 }))
    },
    { wrapper },
  )
  await waitFor(() => expect(sdk.aggregateRecords).toHaveBeenCalledTimes(1))
  await waitFor(() => expect(sdk.queryRecords).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(sdk.traverseBase).toHaveBeenCalledTimes(1))
  const listener = follow.mock.lastCall?.[2] as Listener

  act(() => listener({ type: 'event', name: 'records.changed', resource: 'table', id: 't1' }))
  await waitFor(() => expect(sdk.aggregateRecords).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(sdk.queryRecords).toHaveBeenCalledTimes(4))
  await waitFor(() => expect(sdk.traverseBase).toHaveBeenCalledTimes(2))
})

it('keeps every kind of table data under one root', () => {
  const root = keys.tableData('t1')
  for (const key of [
    keys.records('t1'),
    keys.record('t1', 'r'),
    keys.groups('t1'),
    keys.summaries('t1'),
    keys.links('t1'),
    keys.linkKnown('t1'),
    keys.linkClaims('t1', 'f'),
    keys.aggregate('t1', {}),
    keys.graph('t1', {}),
  ]) {
    expect(key.slice(0, 2)).toEqual(root)
  }
})

it('reads the open branches of a tree again when its table is written', async () => {
  const { queryClient, wrapper } = setup()
  const query = { baseId: 'b1', tableId: 't1', fieldId: 'parent', fieldIds: ['name'] }
  renderHook(() => useTree(query), { wrapper })
  await waitFor(() => expect(sdk.queryRecords).toHaveBeenCalledTimes(1))
  // The tree notices a change once it has seen its change query answer: a
  // write before that is part of the first read.
  await waitFor(() =>
    expect(
      queryClient.getQueryState(keys.graph('t1', { tree: 'parent' }))?.dataUpdatedAt,
    ).toBeGreaterThan(0),
  )

  await act(() => invalidateTableData(queryClient, 't1'))
  await waitFor(() => expect(sdk.queryRecords).toHaveBeenCalledTimes(2))
  await act(() => invalidateTableData(queryClient, 'another'))
  expect(sdk.queryRecords).toHaveBeenCalledTimes(2)
})
