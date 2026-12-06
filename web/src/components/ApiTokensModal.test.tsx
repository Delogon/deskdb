import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type ApiToken,
  useApiTokens,
  useBases,
  useCreateApiToken,
  useRevokeApiToken,
  useSession,
} from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ApiTokensModal } from './ApiTokensModal'

vi.mock('../lib/api/queries', () => ({
  useApiTokens: vi.fn(),
  useBases: vi.fn(),
  useCreateApiToken: vi.fn(),
  useRevokeApiToken: vi.fn(),
  useSession: vi.fn(),
}))

const token: ApiToken = {
  id: 'tok-1',
  name: 'Nightly sync',
  hint: 'Q8pY',
  kind: 'personal',
  grants: [{ workspaceId: 'ws-1', baseIds: ['b-1', 'b-2'], capabilities: ['read'] }],
  lastUsedAt: '2026-12-02T10:00:00Z',
  lastUsedVia: 'mcp',
  calls24h: 42,
  lastTool: 'deskdb_query_records',
  createdAt: '2026-12-01T10:00:00Z',
  expiresAt: '2099-01-01T10:00:00Z',
}

const create = vi.fn()
const revoke = vi.fn()

function renderModal() {
  return render(
    <I18nProvider>
      <ApiTokensModal open onClose={() => {}} />
    </I18nProvider>,
  )
}

describe('ApiTokensModal', () => {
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
    create.mockReset()
    revoke.mockReset()
    vi.mocked(useSession).mockReturnValue({
      session: {
        user: { id: 'u-1', email: 'ada@example.org', name: 'Ada', isAdmin: true },
        workspaces: [{ id: 'ws-1', name: 'Home', role: 'owner', capabilities: [] }],
      },
      loading: false,
    } as unknown as ReturnType<typeof useSession>)
    vi.mocked(useBases).mockReturnValue({
      data: [
        { id: 'b-1', name: 'CRM' },
        { id: 'b-2', name: 'Inventory' },
        { id: 'b-3', name: 'Archive' },
      ],
    } as unknown as ReturnType<typeof useBases>)
    vi.mocked(useApiTokens).mockReturnValue({ data: [token] } as ReturnType<typeof useApiTokens>)
    vi.mocked(useCreateApiToken).mockReturnValue({
      mutate: create,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useCreateApiToken>)
    vi.mocked(useRevokeApiToken).mockReturnValue({
      mutate: revoke,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useRevokeApiToken>)
  })

  it('lists tokens without their secret, with grants in words, and revokes one', () => {
    renderModal()
    expect(screen.getByText('Nightly sync')).toBeTruthy()
    expect(screen.getByText('…Q8pY')).toBeTruthy()
    expect(screen.getByText('Personal')).toBeTruthy()
    expect(screen.getByText(/Home: Read · CRM, Inventory/)).toBeTruthy()
    expect(screen.getByText(/via MCP/)).toBeTruthy()
    expect(
      screen.getByText(/42 calls in the last 24 hours, last tool: deskdb_query_records/),
    ).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Revoke Nightly sync' }))
    expect(revoke).toHaveBeenCalledWith('tok-1', expect.anything())
  })

  it('starts read-only: nothing is chosen and only read is ticked', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Token name'), { target: { value: 'CI' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(screen.getByRole('alert').textContent).toContain('at least one workspace')
    expect(create).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'all' } })
    const read = screen.getByLabelText('Read (always on)') as HTMLInputElement
    expect(read.checked).toBe(true)
    expect(read.disabled).toBe(true)
    for (const label of [
      'Add and change records',
      'Change tables and fields',
      'Delete and restore',
      'Everything else your role allows',
      'See personal data',
    ]) {
      expect((screen.getByLabelText(label) as HTMLInputElement).checked).toBe(false)
    }
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(create).toHaveBeenCalledWith(
      {
        name: 'CI',
        expiresInDays: 90,
        grants: [{ workspaceId: 'ws-1', capabilities: ['read'] }],
      },
      expect.anything(),
    )
  })

  it('shows the secret once', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Token name'), { target: { value: 'CI' } })
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'all' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    const onSuccess = create.mock.calls[0]?.[1]?.onSuccess as (c: unknown) => void
    act(() => onSuccess({ secret: 'dsk_secret', token }))
    const field = screen.getByLabelText('Copy your new token now') as HTMLInputElement
    expect(field.value).toBe('dsk_secret')
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByLabelText('Copy your new token now')).toBeNull()
  })

  it('limits a workspace to chosen bases and sends the capabilities ticked', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Token name'), { target: { value: 'Tidy CRM' } })
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'some' } })

    // Without a base the form refuses.
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(screen.getByRole('alert').textContent).toContain('Choose at least one base for Home')

    fireEvent.click(screen.getByLabelText('CRM'))
    fireEvent.click(screen.getByLabelText('Add and change records'))
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(create).toHaveBeenCalledWith(
      {
        name: 'Tidy CRM',
        expiresInDays: 90,
        grants: [{ workspaceId: 'ws-1', baseIds: ['b-1'], capabilities: ['read', 'records'] }],
      },
      expect.anything(),
    )
  })

  it('keeps manage behind the advanced disclosure, with a warning, and not for chosen bases', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'all' } })
    const advanced = screen.getByText('Advanced').closest('details') as HTMLDetailsElement
    expect(advanced.open).toBe(false)
    expect(advanced.textContent).toContain('Warning')
    const manage = screen.getByLabelText('Everything else your role allows') as HTMLInputElement
    fireEvent.click(manage)
    expect(manage.checked).toBe(true)

    // Choosing bases takes manage away and disables it.
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'some' } })
    const limited = screen.getByLabelText('Everything else your role allows') as HTMLInputElement
    expect(limited.checked).toBe(false)
    expect(limited.disabled).toBe(true)
  })

  it('offers personal data only behind more, and only to owners and admins', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'all' } })
    const more = screen.getByText('More').closest('details') as HTMLDetailsElement
    expect(more.open).toBe(false)
    expect(more.textContent).toContain('See personal data')
  })

  it('does not offer personal data to an editor', () => {
    vi.mocked(useSession).mockReturnValue({
      session: {
        user: { id: 'u-1', email: 'ada@example.org', name: 'Ada', isAdmin: false },
        workspaces: [{ id: 'ws-1', name: 'Home', role: 'editor', capabilities: [] }],
      },
      loading: false,
    } as unknown as ReturnType<typeof useSession>)
    renderModal()
    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'all' } })
    expect(screen.queryByLabelText('See personal data')).toBeNull()
    expect(screen.queryByText('More')).toBeNull()
  })

  it('lists an OAuth token as a read-only row that points to Connected apps', () => {
    vi.mocked(useApiTokens).mockReturnValue({
      data: [{ ...token, id: 'tok-2', name: 'Claude', kind: 'oauth' }],
    } as ReturnType<typeof useApiTokens>)
    renderModal()
    expect(screen.getByText('Claude')).toBeTruthy()
    expect(screen.getByText(/Disconnect it under Account, Connected apps/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Revoke Claude' })).toBeNull()
  })
})
