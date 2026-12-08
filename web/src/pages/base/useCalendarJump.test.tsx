import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as generated from '../../lib/api/generated'
import { nearestRecordMonth } from '../../lib/calendar'
import { useCalendarJump } from './useCalendarJump'

vi.mock('../../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/api/generated')>()
  return { ...actual, queryRecords: vi.fn() }
})
const sdk = vi.mocked(generated)

function page(value?: string) {
  return {
    data: { records: value ? [{ id: 'r', values: { due: value } }] : [] },
    error: undefined,
    request: new Request('http://x', { method: 'POST' }),
    response: new Response(null, { status: 200 }),
  } as never
}

function wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>
}

const input = {
  viewId: 'v1',
  tableId: 't1',
  active: true,
  startField: { id: 'due', type: 'date' },
}

describe('nearestRecordMonth', () => {
  it('prefers the next upcoming record, else the latest past one', () => {
    expect(nearestRecordMonth(new Date(2027, 1, 9), new Date(2026, 5, 3))).toEqual(
      new Date(2027, 1, 1),
    )
    expect(nearestRecordMonth(undefined, new Date(2026, 5, 3))).toEqual(new Date(2026, 5, 1))
    expect(nearestRecordMonth()).toBeUndefined()
  })
})

describe('useCalendarJump', () => {
  beforeEach(() => {
    sdk.queryRecords.mockReset()
  })

  it('moves to the month of the next upcoming record and reports where it came from', async () => {
    sdk.queryRecords.mockImplementation((async ({
      body,
    }: {
      body: { sorts?: { direction: string }[] }
    }) =>
      body.sorts?.[0]?.direction === 'asc' ? page('2099-03-14') : page('2020-01-02')) as never)
    const setFocus = vi.fn()
    const { result } = renderHook(() => useCalendarJump({ ...input, setFocus }), { wrapper })
    await waitFor(() => expect(setFocus).toHaveBeenCalledWith(new Date(2099, 2, 1)))
    await waitFor(() => expect(result.current?.to).toEqual(new Date(2099, 2, 1)))
    expect(result.current?.from.getDate()).toBe(1)
  })

  it('falls back to the latest past record when nothing is upcoming', async () => {
    sdk.queryRecords.mockImplementation((async ({
      body,
    }: {
      body: { sorts?: { direction: string }[] }
    }) => (body.sorts?.[0]?.direction === 'asc' ? page() : page('2020-01-02'))) as never)
    const setFocus = vi.fn()
    renderHook(() => useCalendarJump({ ...input, setFocus }), { wrapper })
    await waitFor(() => expect(setFocus).toHaveBeenCalledWith(new Date(2020, 0, 1)))
  })

  it('asks nothing while the calendar is not waiting on an empty month', () => {
    const setFocus = vi.fn()
    renderHook(() => useCalendarJump({ ...input, active: false, setFocus }), { wrapper })
    expect(sdk.queryRecords).not.toHaveBeenCalled()
    expect(setFocus).not.toHaveBeenCalled()
  })
})
