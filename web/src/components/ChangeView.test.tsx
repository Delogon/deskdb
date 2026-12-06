import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Change, ChangeDetail } from '../lib/api/generated'
import * as generated from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { ChangeView } from './ChangeView'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return { ...actual, getChange: vi.fn(), undoChange: vi.fn() }
})

const sdk = vi.mocked(generated)

function change(rest: Partial<Change> = {}): Change {
  return {
    id: 'change-1',
    baseId: 'base',
    tableId: 'table',
    tableName: 'Tasks',
    kind: 'update',
    source: 'api',
    state: 'done',
    recordCount: 2,
    createdAt: '2026-12-03T10:20:00Z',
    canUndo: true,
    actor: { id: 'u1', name: 'Ada' },
    ...rest,
  }
}

function detail(c: Change, nextCursor?: string): ChangeDetail {
  return {
    change: c,
    nextCursor,
    diffs: [
      {
        action: 'update',
        recordId: 'r1',
        tableId: 'table',
        label: 'Write docs',
        changes: [
          {
            fieldId: 'prio',
            fieldName: 'Priority',
            fieldType: 'number',
            old: { value: 1 },
            new: { value: 9 },
          },
        ],
      },
    ],
  }
}

function view() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider>
        <ChangeView changeId="change-1" />
      </I18nProvider>
    </QueryClientProvider>,
  )
}

describe('ChangeView', () => {
  beforeEach(() => {
    sdk.getChange.mockReset()
    sdk.undoChange.mockReset()
  })
  afterEach(cleanup)

  it('shows the summary and the diffs of a change and pages through them', async () => {
    sdk.getChange.mockImplementation((async (options?: { query?: { cursor?: string } }) => ({
      data: options?.query?.cursor
        ? {
            change: change(),
            diffs: [
              { action: 'update', recordId: 'r2', tableId: 'table', label: 'Ship it', changes: [] },
            ],
          }
        : detail(change(), 'next'),
      response: { ok: true },
    })) as never)
    view()
    expect(await screen.findByText('Write docs')).toBeTruthy()
    expect(screen.getByText('By Ada')).toBeTruthy()
    expect(screen.getByText('2 records')).toBeTruthy()
    expect(screen.getByText('Priority')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Show more records' }))
    expect(await screen.findByText('Ship it')).toBeTruthy()
  })

  it('offers no undo to someone who may not, and says why', async () => {
    sdk.getChange.mockResolvedValue({
      data: detail(change({ canUndo: false, whyNot: 'Only the person who made it can undo it.' })),
      response: { ok: true },
    } as never)
    view()
    expect(await screen.findByText('Only the person who made it can undo it.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Undo this change' })).toBeNull()
  })

  it('undoes a change and says how many records came back', async () => {
    sdk.getChange.mockResolvedValue({ data: detail(change()), response: { ok: true } } as never)
    sdk.undoChange.mockResolvedValue({
      data: { changeId: 'undo-1', conflicts: [], state: 'done', undone: 2 },
      response: { ok: true, status: 200 },
    } as never)
    view()
    fireEvent.click(await screen.findByRole('button', { name: 'Undo this change' }))
    expect(await screen.findByText('Undone: 2 records.')).toBeTruthy()
    expect(sdk.undoChange).toHaveBeenCalledWith({
      path: { changeId: 'change-1' },
      body: { partial: false },
    })
  })

  it('lists the conflicts of a refused undo and undoes the rest', async () => {
    sdk.getChange.mockResolvedValue({ data: detail(change()), response: { ok: true } } as never)
    sdk.undoChange
      .mockResolvedValueOnce({
        error: {
          detail: 'Nothing was undone.',
          conflicts: [
            {
              recordId: 'r1',
              tableId: 'table',
              label: 'Write docs',
              fieldName: 'Priority',
              reason: 'The field has another value now',
            },
          ],
        },
        response: { ok: false, status: 409 },
      } as never)
      .mockResolvedValueOnce({
        data: { changeId: 'undo-1', conflicts: [], state: 'done', undone: 1 },
        response: { ok: true, status: 200 },
      } as never)
    view()
    fireEvent.click(await screen.findByRole('button', { name: 'Undo this change' }))
    expect(await screen.findByText(/Priority: The field has another value now/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo the rest' }))
    await waitFor(() =>
      expect(sdk.undoChange).toHaveBeenLastCalledWith({
        path: { changeId: 'change-1' },
        body: { partial: true },
      }),
    )
    expect(await screen.findByText('Undone: 1 records.')).toBeTruthy()
  })
})
