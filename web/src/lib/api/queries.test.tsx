import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './errors'
import type { BaseOverview, Table, TableSummary } from './generated'
import * as generated from './generated'
import { keys, useManageTables } from './queries'

vi.mock('./generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./generated')>()
  return {
    ...actual,
    renameTable: vi.fn(),
    duplicateTable: vi.fn(),
    reorderTables: vi.fn(),
    trashTable: vi.fn(),
  }
})

const sdk = vi.mocked(generated)

const table = (id: string, name: string, ordinal: number): TableSummary => ({
  id,
  baseId: 'base-1',
  name,
  ordinal,
  createdAt: '2026-01-01T09:00:00.000Z',
})
const first = table('table-1', 'First', 0)
const second = table('table-2', 'Second', 1)
const overviewOf = (tables: TableSummary[]): BaseOverview => ({
  base: {
    id: 'base-1',
    workspaceId: 'ws-1',
    name: 'Projects',
    icon: '',
    color: '',
    createdAt: '2026-01-01T09:00:00.000Z',
  },
  tables: tables.map((item) => ({ ...item, views: [] })),
  trash: [],
})

function setup() {
  const queryClient = new QueryClient()
  queryClient.setQueryData(keys.tables('base-1'), [first, second])
  queryClient.setQueryData(keys.overview('base-1'), overviewOf([first, second]))
  queryClient.setQueryData(keys.trash('ws-1'), [])
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  const { result } = renderHook(() => useManageTables('base-1'), { wrapper })
  const names = (key: readonly unknown[]) =>
    (queryClient.getQueryData<TableSummary[]>(key) ?? []).map(({ name }) => name)
  return { queryClient, result, names }
}

describe('useManageTables', () => {
  beforeEach(() => {
    vi.mocked(sdk.renameTable).mockReset()
    vi.mocked(sdk.duplicateTable).mockReset()
    vi.mocked(sdk.reorderTables).mockReset()
    vi.mocked(sdk.trashTable).mockReset()
  })

  it('renames through the API and shows the new name in the open table at once', async () => {
    const { queryClient, result } = setup()
    queryClient.setQueryData(keys.table('table-1'), { ...first, fields: [], views: [] })
    const renamed: Table = {
      ...first,
      name: 'Renamed',
      fields: [],
      views: [],
      storage: { kind: 'standard', historyPerRecord: true, dedupe: false, retentionDays: null },
    }
    sdk.renameTable.mockResolvedValue({ data: renamed, response: { ok: true } } as never)

    await result.current.mutateAsync({ kind: 'rename', tableId: 'table-1', name: 'Renamed' })

    expect(sdk.renameTable).toHaveBeenCalledWith({
      path: { tableId: 'table-1' },
      body: { name: 'Renamed' },
    })
    expect(queryClient.getQueryData<Table>(keys.table('table-1'))?.name).toBe('Renamed')
    expect(queryClient.getQueryState(keys.tables('base-1'))?.isInvalidated).toBe(true)
    expect(queryClient.getQueryState(keys.overview('base-1'))?.isInvalidated).toBe(true)
  })

  it('duplicates with the records choice as given and answers with the new table', async () => {
    const { result } = setup()
    const copy: Table = {
      storage: { kind: 'standard', historyPerRecord: true, dedupe: false, retentionDays: null },
      id: 'table-copy',
      baseId: 'base-1',
      name: 'First copy',
      ordinal: 2,
      createdAt: '2026-01-02T09:00:00.000Z',
      fields: [],
      views: [],
    }
    sdk.duplicateTable.mockResolvedValue({ data: copy, response: { ok: true } } as never)

    const created = await result.current.mutateAsync({
      kind: 'duplicate',
      tableId: 'table-1',
      name: undefined,
      includeRecords: true,
    })

    expect(sdk.duplicateTable).toHaveBeenCalledWith({
      path: { tableId: 'table-1' },
      body: { name: undefined, includeRecords: true },
    })
    expect(created).toBe(copy)
  })

  it('shows a new order at once', async () => {
    const { queryClient, result, names } = setup()
    sdk.reorderTables.mockResolvedValue({ response: { ok: true } } as never)

    await result.current.mutateAsync({ kind: 'reorder', ids: ['table-2', 'table-1'] })

    expect(sdk.reorderTables).toHaveBeenCalledWith({
      path: { baseId: 'base-1' },
      body: { ids: ['table-2', 'table-1'] },
    })
    expect(names(keys.tables('base-1'))).toEqual(['Second', 'First'])
    const overview = queryClient.getQueryData<BaseOverview>(keys.overview('base-1'))
    expect(overview?.tables?.map(({ name }) => name)).toEqual(['Second', 'First'])
  })

  it('brings the old order back when the server refuses the new one', async () => {
    const { queryClient, result, names } = setup()
    sdk.reorderTables.mockResolvedValue({
      response: { ok: false, status: 422 },
      error: { status: 422, detail: 'The order must contain every item exactly once.' },
    } as never)

    await expect(
      result.current.mutateAsync({ kind: 'reorder', ids: ['table-2', 'table-1'] }),
    ).rejects.toBeInstanceOf(ApiError)
    await waitFor(() => expect(names(keys.tables('base-1'))).toEqual(['First', 'Second']))
    expect(
      queryClient
        .getQueryData<BaseOverview>(keys.overview('base-1'))
        ?.tables?.map(({ name }) => name),
    ).toEqual(['First', 'Second'])
  })

  it('moves a table to the trash and fetches the trash again', async () => {
    const { queryClient, result } = setup()
    sdk.trashTable.mockResolvedValue({ response: { ok: true } } as never)

    await result.current.mutateAsync({ kind: 'trash', tableId: 'table-2' })

    expect(sdk.trashTable).toHaveBeenCalledWith({ path: { tableId: 'table-2' } })
    expect(queryClient.getQueryState(keys.trash('ws-1'))?.isInvalidated).toBe(true)
    expect(queryClient.getQueryState(keys.tables('base-1'))?.isInvalidated).toBe(true)
  })
})
