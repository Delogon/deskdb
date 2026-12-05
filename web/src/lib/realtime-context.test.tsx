import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'
import { alertKeys } from './api/adminAlerts'
import { keys } from './api/queries'
import type { Listener } from './realtime'
import {
  RealtimeProvider,
  useBaseRealtime,
  useInboxRealtime,
  useTableRealtime,
} from './realtime-context'

const follow = vi.hoisted(() => vi.fn())

vi.mock('./realtime', () => ({
  Realtime: class {
    follow = follow
    stop() {}
  },
}))

it('refreshes linked-calculation queries when data in another table of the base changes', () => {
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  const unsubscribe = vi.fn()
  follow.mockReturnValue(unsubscribe)
  const { rerender } = renderHook<void, { activeTable?: string }>(
    ({ activeTable }) => useBaseRealtime('base', activeTable),
    {
      initialProps: { activeTable: 'table-with-calculations' },
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={queryClient}>
          <RealtimeProvider enabled>{children}</RealtimeProvider>
        </QueryClientProvider>
      ),
    },
  )
  const listener = () => follow.mock.lastCall?.[2] as Listener
  const sendChange = (tableId: string) =>
    act(() => listener()({ type: 'event', name: 'table.data.changed', payload: { tableId } }))

  expect(follow).toHaveBeenLastCalledWith('base', 'base', expect.any(Function))
  sendChange('table-with-calculations')
  expect(invalidate).not.toHaveBeenCalled()

  sendChange('another-table-in-the-base')
  expect(invalidate.mock.calls).toEqual(
    [keys.records, keys.recordDetails, keys.groups, keys.summaries].map((key) => [
      { queryKey: key('table-with-calculations') },
    ]),
  )

  invalidate.mockClear()
  rerender({ activeTable: undefined })
  expect(unsubscribe).toHaveBeenCalled()
  sendChange('another-table-in-the-base')
  expect(invalidate).not.toHaveBeenCalled()
})

it('reads a record again when it changes while its first read is under way', async () => {
  const queryClient = new QueryClient()
  follow.mockReturnValue(vi.fn())
  const answers: ((value: string) => void)[] = []
  const queryFn = vi.fn(() => new Promise<string>((resolve) => answers.push(resolve)))
  const { result } = renderHook(
    () => {
      useTableRealtime('table')
      return useQuery({ queryKey: keys.record('table', 'record'), queryFn })
    },
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={queryClient}>
          <RealtimeProvider enabled>{children}</RealtimeProvider>
        </QueryClientProvider>
      ),
    },
  )
  await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(1))
  const listener = follow.mock.lastCall?.[2] as Listener

  // The record changes after the first read started and before it answered.
  act(() => listener({ type: 'event', name: 'records.changed', resource: 'table', id: 'table' }))
  expect(queryFn).toHaveBeenCalledTimes(2)
  await act(async () => {
    answers[0]?.('before the change')
    answers[1]?.('after the change')
  })
  await waitFor(() => expect(result.current.data).toBe('after the change'))
})

it('reads the table again once the server takes its subscription', () => {
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  follow.mockReturnValue(vi.fn())
  renderHook(() => useTableRealtime('table'), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>
        <RealtimeProvider enabled>{children}</RealtimeProvider>
      </QueryClientProvider>
    ),
  })
  expect(follow).toHaveBeenLastCalledWith('table', 'table', expect.any(Function))
  const listener = follow.mock.lastCall?.[2] as Listener
  expect(invalidate).not.toHaveBeenCalled()

  // A change committed before this answer was never announced to the page.
  act(() => listener({ type: 'subscribed', resource: 'table', id: 'table' }))
  const invalidated = invalidate.mock.calls.map(([filters]) => filters?.queryKey)
  expect(invalidated).toEqual(
    expect.arrayContaining([
      keys.table('table'),
      keys.records('table'),
      keys.recordDetails('table'),
      keys.links('table'),
    ]),
  )
})

it('refreshes the instance alerts when the server announces a change (M5-S05)', () => {
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  follow.mockReturnValue(vi.fn())
  renderHook(() => useInboxRealtime('admin-user'), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>
        <RealtimeProvider enabled>{children}</RealtimeProvider>
      </QueryClientProvider>
    ),
  })
  expect(follow).toHaveBeenLastCalledWith('user', 'admin-user', expect.any(Function))
  const listener = follow.mock.lastCall?.[2] as Listener
  act(() => listener({ type: 'event', name: 'alerts.changed', resource: 'user', id: 'admin-user' }))
  expect(invalidate).toHaveBeenCalledWith({ queryKey: alertKeys.all })
})
