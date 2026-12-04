import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type UserEntry, useAdminUsers, useUserAction } from '../../../lib/api/admin'
import { I18nProvider } from '../../../lib/i18n'
import { UsersSection } from './UsersSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminUsers: vi.fn(),
  useUserAction: vi.fn(),
}))

const ada: UserEntry = {
  id: 'u-1',
  email: 'ada@example.org',
  name: 'Ada',
  isAdmin: true,
  disabled: false,
  twoFactor: true,
  createdAt: '2026-01-01T10:00:00Z',
  lastSignIn: '2026-12-01T10:00:00Z',
  workspaces: [{ id: 'w-1', name: 'Home', role: 'owner' }],
}
const grace: UserEntry = {
  ...ada,
  id: 'u-2',
  email: 'grace@example.org',
  name: 'Grace',
  isAdmin: false,
  twoFactor: false,
  lastSignIn: undefined,
  workspaces: [],
}
const gone: UserEntry = {
  ...grace,
  id: 'u-3',
  email: 'gone@example.org',
  name: 'Gone',
  disabled: true,
}

const mutate = vi.fn()

function setup(items: UserEntry[], total = items.length, error: unknown = null) {
  vi.mocked(useAdminUsers).mockReturnValue({
    data: { items, total },
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useUserAction).mockReturnValue({ mutate, isPending: false, error } as never)
  render(
    <I18nProvider>
      <UsersSection />
    </I18nProvider>,
  )
}

describe('UsersSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    vi.mocked(useAdminUsers).mockReset()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
  })

  it('lists accounts with their workspaces, last sign-in and state', () => {
    setup([ada, grace, gone])
    const rows = screen.getAllByRole('row')
    expect(within(rows[1] as HTMLElement).getByText('Ada')).toBeTruthy()
    expect(within(rows[1] as HTMLElement).getByText('Home (owner)')).toBeTruthy()
    expect(within(rows[1] as HTMLElement).getByText('Admin')).toBeTruthy()
    expect(within(rows[1] as HTMLElement).getByText('Second factor')).toBeTruthy()
    expect(within(rows[2] as HTMLElement).getByText('Never')).toBeTruthy()
    expect(within(rows[3] as HTMLElement).getByText('Disabled')).toBeTruthy()
  })

  it('searches by what is typed, from the first page', async () => {
    setup([ada])
    fireEvent.change(screen.getByLabelText('Search users'), { target: { value: 'ada' } })
    await waitFor(() => expect(useAdminUsers).toHaveBeenLastCalledWith('ada', 0))
  })

  it('disables an account after confirming, and enables a disabled one at once', () => {
    setup([ada, gone])
    fireEvent.click(screen.getByRole('button', { name: 'Disable: Ada' }))
    expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining('Ada'))
    expect(mutate).toHaveBeenCalledWith({ kind: 'disable', id: 'u-1' }, expect.anything())
    mutate.mockReset()
    fireEvent.click(screen.getByRole('button', { name: 'Enable: Gone' }))
    expect(mutate).toHaveBeenCalledWith({ kind: 'enable', id: 'u-3' }, expect.anything())
    // A disabled account gets no password reset.
    expect(screen.queryByRole('button', { name: 'Send password reset: Gone' })).toBeNull()
  })

  it('does nothing when the confirmation is declined', () => {
    setup([ada])
    vi.mocked(window.confirm).mockReturnValue(false)
    fireEvent.click(screen.getByRole('button', { name: 'Disable: Ada' }))
    expect(mutate).not.toHaveBeenCalled()
  })

  it('grants and revokes admin, resets second factors and sends a reset link', () => {
    setup([ada, grace])
    fireEvent.click(screen.getByRole('button', { name: 'Remove admin: Ada' }))
    expect(mutate).toHaveBeenLastCalledWith({ kind: 'revokeAdmin', id: 'u-1' }, expect.anything())
    fireEvent.click(screen.getByRole('button', { name: 'Make admin: Grace' }))
    expect(mutate).toHaveBeenLastCalledWith({ kind: 'grantAdmin', id: 'u-2' }, expect.anything())
    fireEvent.click(screen.getByRole('button', { name: 'Reset second factor: Ada' }))
    expect(mutate).toHaveBeenLastCalledWith({ kind: 'resetFactors', id: 'u-1' }, expect.anything())
    // Only an account with a second factor can have it reset.
    expect(screen.queryByRole('button', { name: 'Reset second factor: Grace' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Send password reset: Grace' }))
    expect(mutate).toHaveBeenLastCalledWith(
      { kind: 'sendPasswordReset', id: 'u-2', lang: 'en' },
      expect.anything(),
    )
  })

  it("shows the server's refusal, such as the last admin", () => {
    setup([ada], 1, new Error('This is the last administrator.'))
    expect(screen.getByRole('alert').textContent).toContain('last administrator')
  })

  it('pages through the list', () => {
    setup([ada], 60)
    expect(screen.getByText('1–25 of 60')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(useAdminUsers).toHaveBeenLastCalledWith('', 25)
    expect((screen.getByRole('button', { name: 'Previous' }) as HTMLButtonElement).disabled).toBe(
      false,
    )
  })
})
