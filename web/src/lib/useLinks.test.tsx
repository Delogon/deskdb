import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getTable, queryRecords, type RecordsPage } from './api/generated'
import { type Field, keys } from './api/queries'
import { useLinkClaims, useLinkLabels } from './useLinks'

vi.mock('./api/generated', () => ({ getTable: vi.fn(), queryRecords: vi.fn() }))

const getTableMock = vi.mocked(getTable)
const queryRecordsMock = vi.mocked(queryRecords)

function field(id: string, extra: Partial<Field>): Field {
  return {
    id,
    tableId: 't1',
    name: id,
    description: '',
    type: 'text',
    options: {},
    ordinal: 0,
    isPrimary: false,
    required: false,
    unique: false,
    readOnly: false,
    sortable: true,
    virtual: false,
    ...extra,
  }
}

const owners = (relation: 'oneToMany' | 'manyToMany') =>
  field('owners', {
    type: 'link',
    virtual: true,
    options: { targetTableId: 't2', relation, deleteBehavior: 'clearReference' },
    link: { targetTableId: 't2', relation, deleteBehavior: 'clearReference', selfLink: false },
  })

const record = (id: string, name: string | null) => ({
  id,
  createdAt: '2026-12-03T00:00:00Z',
  updatedAt: '2026-12-03T00:00:00Z',
  values: name === null ? {} : { name },
})

/** What the generated client answers with: the data, and that the server said yes. */
function answer<T>(data: T) {
  return { data, response: { ok: true } } as never
}

function setup() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  return { queryClient, wrapper }
}

describe('useLinkLabels', () => {
  beforeEach(() => {
    queryRecordsMock.mockReset()
    getTableMock.mockReset()
    getTableMock.mockImplementation(async () =>
      answer({
        id: 't2',
        baseId: 'b1',
        name: 'People',
        ordinal: 0,
        createdAt: '',
        views: [],
        fields: [field('name', { isPrimary: true })],
      }),
    )
  })

  it('names the linked records page by page, with one placeholder for blank titles', async () => {
    const pages: RecordsPage[] = [
      { records: [record('a1', 'Ada'), record('a2', '')], nextCursor: 'page-2' },
      { records: [record('z9', 'Zed')] },
    ]
    queryRecordsMock.mockImplementation(async (options) => {
      const body = options.body as { cursor?: string; fieldIds?: string[] }
      expect(body.fieldIds).toEqual(['name'])
      return answer((body.cursor ? pages[1] : pages[0]) ?? { records: [] })
    })
    const { wrapper } = setup()
    const { result, rerender } = renderHook(
      ({ records }: { records: { values: Record<string, unknown> }[] }) =>
        useLinkLabels({
          tableId: 't1',
          fields: [owners('manyToMany')],
          records,
          untitled: 'Untitled record',
        }),
      {
        wrapper,
        initialProps: { records: [{ values: { owners: ['a1'] } }] },
      },
    )

    // Nothing is named until the first page arrived.
    expect(result.current.owners).toBeUndefined()
    await waitFor(() => expect(result.current.owners).toEqual({ a1: 'Ada', a2: 'Untitled record' }))
    // Every linked record is named, so no second page is read.
    expect(queryRecordsMock).toHaveBeenCalledTimes(1)

    // A record linked further down the table reads the next page, with its cursor.
    rerender({ records: [{ values: { owners: ['a1', 'z9'] } }] })
    await waitFor(() => expect(result.current.owners?.z9).toBe('Zed'))
    expect(queryRecordsMock).toHaveBeenCalledTimes(2)
    const secondCall = queryRecordsMock.mock.calls[1]?.[0]
    expect((secondCall?.body as { cursor?: string } | undefined)?.cursor).toBe('page-2')
  })

  it('takes a label the picker has seen, and leaves a record beyond the pages unnamed', async () => {
    queryRecordsMock.mockImplementation(async () => answer({ records: [record('a1', 'Ada')] }))
    const { queryClient, wrapper } = setup()
    const { result } = renderHook(
      () =>
        useLinkLabels({
          tableId: 't1',
          fields: [owners('manyToMany')],
          records: [{ values: { owners: ['a1', 'x7'] } }],
          untitled: 'Untitled record',
        }),
      { wrapper },
    )
    await waitFor(() => expect(result.current.owners?.a1).toBe('Ada'))
    // x7 is in no page; it stays unnamed and a cell shows it by its id.
    expect(result.current.owners?.x7).toBeUndefined()
    expect(queryRecordsMock).toHaveBeenCalledTimes(1)

    // The picker saw x7, so every cell can name it now.
    act(() => {
      queryClient.setQueryData(keys.linkKnown('t2'), { x7: 'Xavier' })
    })
    await waitFor(() => expect(result.current.owners?.x7).toBe('Xavier'))
  })
})

describe('useLinkClaims', () => {
  beforeEach(() => {
    queryRecordsMock.mockReset()
  })

  it('reads who claims which record for a one-to-many field, and nothing for many-to-many', async () => {
    queryRecordsMock.mockImplementation(async () =>
      answer({
        records: [
          record('r1', 'First'),
          { ...record('r2', 'Second'), values: { owners: ['p1', 'p2'] } },
        ],
      }),
    )
    const { wrapper } = setup()
    const { result } = renderHook(
      ({ relation }: { relation: 'oneToMany' | 'manyToMany' }) =>
        useLinkClaims('t1', [owners(relation)]),
      { wrapper, initialProps: { relation: 'oneToMany' } },
    )
    await waitFor(() => expect(result.current.owners?.get('p1')).toEqual(['r2']))
    expect(result.current.owners?.get('p2')).toEqual(['r2'])
    expect(queryRecordsMock).toHaveBeenCalledTimes(1)
    const body = queryRecordsMock.mock.calls[0]?.[0].body as {
      filter: { fieldId: string; operator: string }
      fieldIds: string[]
    }
    expect(body.filter).toEqual({ fieldId: 'owners', operator: 'isNotEmpty' })
    expect(body.fieldIds).toEqual(['owners'])

    // A many-to-many field keeps no claims and asks for none.
    queryRecordsMock.mockClear()
    const many = renderHook(() => useLinkClaims('t1', [owners('manyToMany')]), { wrapper })
    expect(many.result.current.owners).toBeUndefined()
    expect(queryRecordsMock).not.toHaveBeenCalled()
  })
})
