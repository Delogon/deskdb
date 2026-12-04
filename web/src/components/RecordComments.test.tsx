import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { commentKeys } from '../lib/api/comments'
import type { Comment, CommentsPage } from '../lib/api/generated'
import * as generated from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { RecordComments } from './RecordComments'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return { ...actual, listRecordComments: vi.fn() }
})

const sdk = vi.mocked(generated)

function comment(id: string, body: string, rest: Partial<Comment> = {}): Comment {
  return {
    id,
    tableId: 'table',
    recordId: 'record',
    body,
    mentions: [],
    attachments: [],
    createdAt: '2026-12-04T10:00:00Z',
    canEdit: false,
    canDelete: false,
    author: { id: 'user-ada', name: 'Ada' },
    ...rest,
  }
}

function renderComments(canComment: boolean, focusId?: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider>
        <RecordComments
          tableId="table"
          recordId="record"
          canComment={canComment}
          focusId={focusId}
        />
      </I18nProvider>
    </QueryClientProvider>,
  )
  return queryClient
}

describe('RecordComments', () => {
  beforeEach(() => sdk.listRecordComments.mockReset())

  it('shows sanitised comments, the linked one highlighted, and refetches on demand', async () => {
    const page: CommentsPage = {
      comments: [
        comment('c2', '<p>Done <img src=x onerror="window.hacked=1"></p>', {
          canEdit: true,
          canDelete: true,
          editedAt: '2026-12-04T11:00:00Z',
          attachments: [
            {
              id: 'f1',
              name: 'notes.txt',
              contentType: 'text/plain',
              size: 5,
              hasThumbnail: false,
              uploadedAt: '2026-12-04T10:00:00Z',
            },
          ],
        }),
        comment(
          'c1',
          '<p>Hello <span data-type="mention" data-id="01930000-0000-7000-8000-000000000001">@Grace</span></p>',
        ),
      ],
    }
    sdk.listRecordComments.mockImplementation((async () => ({
      data: page,
      response: { ok: true },
    })) as never)

    const queryClient = renderComments(false, 'c1')
    expect(await screen.findByText('@Grace')).toBeTruthy()
    expect(screen.getByText('Your role can read the comments but not write them.')).toBeTruthy()
    await waitFor(() => expect(document.querySelector('img')).toBeNull())
    expect((window as { hacked?: number }).hacked).toBeUndefined()
    expect(screen.getByText('(edited)')).toBeTruthy()
    expect(screen.getByText('notes.txt')).toBeTruthy()
    // Only the comment the caller wrote offers editing.
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Delete' })).toHaveLength(1)
    expect(document.getElementById('comment-c1')?.getAttribute('aria-current')).toBe('true')

    // A comments.changed event for the record refetches it.
    const calls = sdk.listRecordComments.mock.calls.length
    await queryClient.invalidateQueries({ queryKey: commentKeys.record('table', 'record') })
    await waitFor(() => expect(sdk.listRecordComments.mock.calls.length).toBeGreaterThan(calls))
  })

  it('offers the composer to whoever may comment', async () => {
    sdk.listRecordComments.mockImplementation((async () => ({
      data: { comments: [] },
      response: { ok: true },
    })) as never)
    renderComments(true)
    expect(await screen.findByText('No comments yet.')).toBeTruthy()
    expect(await screen.findByRole('textbox', { name: 'Comment' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Comment' })).toBeTruthy()
  })
})
