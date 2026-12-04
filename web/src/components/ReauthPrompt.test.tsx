import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useIdentities } from '../lib/api/identities'
import { useReauthenticate, useTwoFactor } from '../lib/api/twoFactor'
import { I18nProvider } from '../lib/i18n'
import { ReauthPrompt } from './ReauthPrompt'

vi.mock('../lib/api/identities', () => ({ useIdentities: vi.fn() }))
vi.mock('../lib/api/twoFactor', () => ({ useReauthenticate: vi.fn(), useTwoFactor: vi.fn() }))
vi.mock('../lib/webauthn', () => ({ passkeyCancelled: () => false, passkeysSupported: () => true }))

const mutate = vi.fn()

function setup(totp: boolean, passkeys: number) {
  vi.mocked(useIdentities).mockReturnValue({
    data: { hasPassword: true },
    isPending: false,
  } as unknown as ReturnType<typeof useIdentities>)
  vi.mocked(useTwoFactor).mockReturnValue({
    data: { totp, passkeys: Array.from({ length: passkeys }, (_, i) => ({ id: String(i) })) },
    isPending: false,
  } as unknown as ReturnType<typeof useTwoFactor>)
  vi.mocked(useReauthenticate).mockReturnValue({
    mutate,
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useReauthenticate>)
  render(
    <I18nProvider>
      <ReauthPrompt onDone={() => {}} onCancel={() => {}} />
    </I18nProvider>,
  )
}

describe('ReauthPrompt', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('asks for the password when the account has no second factor', () => {
    setup(false, 0)
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: /confirm/i }))
    expect(mutate.mock.calls[0]?.[0]).toEqual({ password: 'pw' })
  })

  it('asks for a code, not the password, when the account has an authenticator app', () => {
    setup(true, 0)
    expect(screen.queryByLabelText('Password')).toBeNull()
    fireEvent.change(screen.getByLabelText('Code from your authenticator app'), {
      target: { value: '123456' },
    })
    fireEvent.click(screen.getByRole('button', { name: /confirm/i }))
    expect(mutate.mock.calls[0]?.[0]).toEqual({ code: '123456' })
  })

  it('offers only the passkey when that is the only second factor', () => {
    setup(false, 1)
    expect(screen.queryByLabelText('Password')).toBeNull()
    expect(screen.getByRole('button', { name: /passkey/i })).toBeTruthy()
  })
})
