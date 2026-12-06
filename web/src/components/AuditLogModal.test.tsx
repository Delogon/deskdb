import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { auditQuery } from '../lib/api/audit'
import * as generated from '../lib/api/generated'
import { useSession, useWorkspaceMembers } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { AuditLogModal } from './AuditLogModal'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return { ...actual, listAuditEvents: vi.fn(), verifyAuditLog: vi.fn() }
})

vi.mock('../lib/api/queries', () => ({
  useSession: vi.fn(),
  useWorkspaceMembers: vi.fn(),
}))

const sdk = vi.mocked(generated)

function session(role: string, capabilities: string[]) {
  vi.mocked(useSession).mockReturnValue({
    session: {
      user: { id: 'u-1', email: 'ada@example.org', name: 'Ada', isAdmin: false },
      workspaces: [{ id: 'ws-1', name: 'Home', role, capabilities }],
    },
    loading: false,
  } as unknown as ReturnType<typeof useSession>)
}

function page(p: object) {
  return { data: p, error: undefined, request: new Request('http://x'), response: new Response() }
}

function renderModal() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <AuditLogModal open onClose={() => {}} workspaceId="ws-1" />
      </I18nProvider>
    </QueryClientProvider>,
  )
}

describe('auditQuery', () => {
  it('turns whole days into a time range that ends after the last day', () => {
    const q = auditQuery({ action: 'field.', fromDay: '2026-12-01', toDay: '2026-12-01' })
    expect(q.action).toBe('field.')
    expect(new Date(q.to ?? '').getTime() - new Date(q.from ?? '').getTime()).toBe(86_400_000)
    expect(auditQuery({})).toEqual({})
  })

  it('passes the token and the channel on', () => {
    expect(auditQuery({ token: ' abc ', via: 'mcp' })).toEqual({ token: 'abc', via: 'mcp' })
  })
})

describe('AuditLogModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    sdk.listAuditEvents.mockReset()
    vi.mocked(useWorkspaceMembers).mockReturnValue({
      data: [{ id: 'u-2', name: 'Grace', email: 'grace@example.org', role: 'editor' }],
    } as unknown as ReturnType<typeof useWorkspaceMembers>)
  })

  it('lists events, filters by person and pages to older events', async () => {
    session('admin', ['workspace.read', 'audit.read'])
    sdk.listAuditEvents
      .mockResolvedValueOnce(
        page({
          events: [
            {
              id: '9',
              at: '2026-12-03T10:20:00Z',
              action: 'member.role_change',
              actor: { id: 'u-1', name: 'Ada', email: 'ada@example.org' },
              objectType: 'user',
              objectId: 'u-2',
              ip: '127.0.0.1',
              userAgent: 'test',
              details: { from: 'viewer', to: 'editor' },
            },
          ],
          nextCursor: '9',
        }) as never,
      )
      .mockResolvedValueOnce(
        page({
          events: [
            {
              id: '3',
              at: '2026-12-01T08:00:00Z',
              action: 'records.create',
              objectType: 'table',
              objectId: 't-1',
              ip: '',
              userAgent: '',
              details: { count: 1 },
            },
          ],
        }) as never,
      )
      .mockResolvedValue(page({ events: [] }) as never)

    renderModal()
    expect(await screen.findByText('member.role_change')).toBeTruthy()
    expect(screen.getByText('viewer → editor')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Show older events' }))
    expect(await screen.findByText('records.create')).toBeTruthy()
    expect(screen.getByText('No one (anonymous or system)')).toBeTruthy()
    expect(sdk.listAuditEvents.mock.calls[1]?.[0]?.query?.cursor).toBe('9')

    fireEvent.change(screen.getByLabelText('Person'), { target: { value: 'u-2' } })
    await waitFor(() =>
      expect(sdk.listAuditEvents.mock.calls.at(-1)?.[0]?.query?.actor).toBe('u-2'),
    )
    expect(await screen.findByText('No events match these filters.')).toBeTruthy()
  })

  it('tells members without the right that the log is for owners and admins', () => {
    session('editor', ['workspace.read'])
    renderModal()
    expect(screen.getByText('Only owners and admins can read the audit log.')).toBeTruthy()
    expect(sdk.listAuditEvents).not.toHaveBeenCalled()
  })

  it('checks the chain and names the first broken row', async () => {
    session('admin', ['workspace.read', 'audit.read'])
    sdk.listAuditEvents.mockResolvedValue(page({ events: [] }) as never)
    const base = {
      checkedAt: '2026-12-06T00:00:00Z',
      rowsChecked: 5,
      pendingRows: 0,
      firstSeq: 1,
      headSeq: 5,
      anchorsChecked: 1,
      pruneMarkers: 0,
      unsignedAnchors: 1,
    }
    sdk.verifyAuditLog
      .mockResolvedValueOnce(page({ ...base, status: 'ok' }) as never)
      .mockResolvedValueOnce(
        page({
          ...base,
          status: 'broken',
          broken: { seq: 3, id: 7, code: 'content_changed', detail: 'x' },
        }) as never,
      )
    renderModal()
    fireEvent.click(await screen.findByRole('button', { name: 'Check integrity' }))
    expect(
      await screen.findByText('The log is intact: 5 rows checked, 1 anchors match.'),
    ).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Check integrity' }))
    expect(await screen.findByText(/First broken row: position 3, id 7/)).toBeTruthy()
    expect(screen.getByText('The row was changed after it was written.')).toBeTruthy()
  })
})
