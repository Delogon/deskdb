import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { RecordHistoryEntry, RecordHistoryPage } from '../lib/api/generated'
import * as generated from '../lib/api/generated'
import { keys } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { groupHistory, RecordHistory } from './RecordHistory'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return { ...actual, listRecordHistory: vi.fn() }
})

const sdk = vi.mocked(generated)

const ada = { id: 'user-ada', name: 'Ada' }
const grace = { id: 'user-grace', name: 'Grace' }

function entry(
  id: string,
  at: string,
  actor: typeof ada | undefined,
  rest: Partial<RecordHistoryEntry> = {},
): RecordHistoryEntry {
  return { id, at, actor, action: 'update', source: 'web', changes: [], ...rest }
}

describe('groupHistory', () => {
  it('groups entries by person and time, newest first', () => {
    const groups = groupHistory([
      entry('5', '2026-12-03T10:20:00Z', ada),
      entry('4', '2026-12-03T10:15:00Z', ada),
      entry('3', '2026-12-03T10:14:00Z', grace),
      entry('2', '2026-12-03T09:00:00Z', grace),
      entry('1', '2026-12-03T08:00:00Z', undefined),
    ])
    expect(groups.map((g) => g.entries.map((e) => e.id))).toEqual([['5', '4'], ['3'], ['2'], ['1']])
    expect(groups[0]?.actorName).toBe('Ada')
    expect(groups[3]?.actorName).toBeUndefined()
  })
})

describe('RecordHistory', () => {
  beforeEach(() => sdk.listRecordHistory.mockReset())

  it('shows readable diffs and refetches when the record changes', async () => {
    const first: RecordHistoryPage = {
      entries: [
        entry('2', '2026-12-03T10:20:00Z', ada, {
          changes: [
            {
              fieldId: 'stage',
              fieldName: 'Stage',
              fieldType: 'singleSelect',
              old: {
                value: 'opt-open',
                items: [{ id: 'opt-open', label: 'Open', color: '#2457e6' }],
              },
              new: {
                value: 'opt-done',
                items: [{ id: 'opt-done', label: 'Done', color: '#1a7f37' }],
              },
            },
          ],
        }),
        entry('1', '2026-12-03T10:15:00Z', ada, {
          action: 'create',
          source: 'import',
          changeId: 'change-9',
          changeRecords: 12,
          changes: [
            {
              fieldId: 'name',
              fieldName: 'Name',
              fieldType: 'text',
              old: { value: null },
              new: { value: 'Launch' },
            },
          ],
        }),
      ],
      nextCursor: '1',
    }
    const older: RecordHistoryPage = { entries: [entry('0', '2026-12-02T10:00:00Z', grace)] }
    sdk.listRecordHistory.mockImplementation((async (options?: {
      query?: { cursor?: string }
    }) => ({
      data: options?.query?.cursor ? older : first,
      response: { ok: true },
    })) as never)

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <RecordHistory
            tableId="table"
            recordId="record"
            fields={[{ id: 'name', name: 'Name', type: 'text' }]}
          />
        </I18nProvider>
      </QueryClientProvider>,
    )

    expect(await screen.findByText('changed Stage')).toBeTruthy()
    expect(screen.getByText('Open').className).toContain('line-through')
    expect(screen.getByText('Done')).toBeTruthy()
    expect(screen.getByText('created this record · via an import')).toBeTruthy()
    expect(screen.getByText('Launch')).toBeTruthy()
    // M6-A02: an entry that is part of a change of several records links to it.
    expect(screen.getByRole('button', { name: /Part of a change of 12 records/ })).toBeTruthy()
    // Both of Ada's entries are one group.
    expect(screen.getAllByText('Ada')).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Show older changes' }))
    expect(await screen.findByText('Grace')).toBeTruthy()

    // A records change for the table, as realtime reports it, fetches the
    // history again.
    const calls = sdk.listRecordHistory.mock.calls.length
    await queryClient.invalidateQueries({ queryKey: keys.recordDetails('table') })
    await waitFor(() => expect(sdk.listRecordHistory.mock.calls.length).toBeGreaterThan(calls))
  })
})
