import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type ApiToken,
  useApiTokens,
  useCreateApiToken,
  useRevokeApiToken,
  useSession,
} from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ApiTokensModal } from './ApiTokensModal'

vi.mock('../lib/api/queries', () => ({
  useApiTokens: vi.fn(),
  useCreateApiToken: vi.fn(),
  useRevokeApiToken: vi.fn(),
  useSession: vi.fn(),
}))

const token: ApiToken = {
  id: 'tok-1',
  name: 'Nightly sync',
  hint: 'Q8pY',
  scopes: [{ workspaceId: 'ws-1', access: 'read' }],
  createdAt: '2026-12-01T10:00:00Z',
  expiresAt: '2099-01-01T10:00:00Z',
}

const create = vi.fn()
const revoke = vi.fn()

function renderModal() {
  render(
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

  it('lists tokens without their secret and revokes one', () => {
    renderModal()
    expect(screen.getByText('Nightly sync')).toBeTruthy()
    expect(screen.getByText('…Q8pY')).toBeTruthy()
    expect(screen.getByText('Home: Read')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Revoke Nightly sync' }))
    expect(revoke).toHaveBeenCalledWith('tok-1', expect.anything())
  })

  it('needs a workspace, then shows the secret once', () => {
    renderModal()
    fireEvent.change(screen.getByLabelText('Token name'), { target: { value: 'CI' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(screen.getByRole('alert').textContent).toContain('at least one workspace')
    expect(create).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText('Access to Home'), { target: { value: 'write' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
    expect(create).toHaveBeenCalledWith(
      { name: 'CI', expiresInDays: 90, scopes: [{ workspaceId: 'ws-1', access: 'write' }] },
      expect.anything(),
    )

    const onSuccess = create.mock.calls[0]?.[1]?.onSuccess as (c: unknown) => void
    act(() => onSuccess({ secret: 'dsk_secret', token }))
    const field = screen.getByLabelText('Copy your new token now') as HTMLInputElement
    expect(field.value).toBe('dsk_secret')
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByLabelText('Copy your new token now')).toBeNull()
  })
})
