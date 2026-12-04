import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api/errors'
import { useIdentities } from '../lib/api/identities'
import * as twoFactor from '../lib/api/twoFactor'
import { I18nProvider } from '../lib/i18n'
import { ToastProvider } from './Toast'
import { TwoFactorSection } from './TwoFactorSection'

vi.mock('../lib/api/identities', () => ({ useIdentities: vi.fn() }))
vi.mock('../lib/api/twoFactor', () => ({
  useTwoFactor: vi.fn(),
  useStartTotp: vi.fn(),
  useConfirmTotp: vi.fn(),
  useDisableTotp: vi.fn(),
  useReplaceRecoveryCodes: vi.fn(),
  useAddPasskey: vi.fn(),
  useRenamePasskey: vi.fn(),
  useDeletePasskey: vi.fn(),
  useReauthenticate: vi.fn(),
}))

type Callbacks = { onSuccess?: (value: unknown) => void; onError?: (error: unknown) => void }

const mutation = (mutate: ReturnType<typeof vi.fn>) =>
  ({ mutate, isPending: false, error: null, reset: vi.fn() }) as never

const status = {
  enabled: false,
  totp: false,
  totpAvailable: true,
  recoveryCodesLeft: 0,
  passkeys: [],
  session: { methods: ['password'], twoFactor: false, hasSecondFactor: false, recentUntil: '' },
}

const startTotp = vi.fn()
const confirmTotp = vi.fn()
const disableTotp = vi.fn()
const reauthenticate = vi.fn()

function renderSection() {
  render(
    <I18nProvider>
      <ToastProvider>
        <TwoFactorSection open />
      </ToastProvider>
    </I18nProvider>,
  )
}

describe('TwoFactorSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    for (const fn of [startTotp, confirmTotp, disableTotp, reauthenticate]) fn.mockReset()
    vi.mocked(useIdentities).mockReturnValue({
      data: { hasPassword: true, identities: [], available: [] },
      isPending: false,
    } as never)
    vi.mocked(twoFactor.useTwoFactor).mockReturnValue({ data: status, isPending: false } as never)
    vi.mocked(twoFactor.useStartTotp).mockReturnValue(mutation(startTotp))
    vi.mocked(twoFactor.useConfirmTotp).mockReturnValue(mutation(confirmTotp))
    vi.mocked(twoFactor.useDisableTotp).mockReturnValue(mutation(disableTotp))
    vi.mocked(twoFactor.useReplaceRecoveryCodes).mockReturnValue(mutation(vi.fn()))
    vi.mocked(twoFactor.useAddPasskey).mockReturnValue(mutation(vi.fn()))
    vi.mocked(twoFactor.useRenamePasskey).mockReturnValue(mutation(vi.fn()))
    vi.mocked(twoFactor.useDeletePasskey).mockReturnValue(mutation(vi.fn()))
    vi.mocked(twoFactor.useReauthenticate).mockReturnValue(mutation(reauthenticate))
  })

  it('sets up the authenticator app and shows the recovery codes once', () => {
    startTotp.mockImplementation((_: unknown, cb: Callbacks) =>
      cb.onSuccess?.({ secret: 'ABCD', uri: 'otpauth://totp/x', qrCode: 'data:image/svg+xml,x' }),
    )
    confirmTotp.mockImplementation((_: unknown, cb: Callbacks) =>
      cb.onSuccess?.({ codes: ['aaaa-bbbb-cccc-dddd', 'eeee-ffff-gggg-hhhh'] }),
    )
    renderSection()
    fireEvent.click(screen.getByRole('button', { name: 'Set up' }))
    expect(screen.getByAltText('QR code for your authenticator app')).toBeTruthy()
    expect(screen.getByText('ABCD')).toBeTruthy()

    fireEvent.change(screen.getByLabelText('Six-digit code'), { target: { value: '123456' } })
    fireEvent.click(screen.getByRole('button', { name: 'Turn on' }))
    expect(confirmTotp).toHaveBeenCalledWith('123456', expect.anything())
    expect(screen.getByText('aaaa-bbbb-cccc-dddd')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'I saved them' }))
    expect(screen.queryByText('aaaa-bbbb-cccc-dddd')).toBeNull()
  })

  it('asks who it is when the server wants a recent sign-in, then runs the change again', () => {
    vi.mocked(twoFactor.useTwoFactor).mockReturnValue({
      data: { ...status, enabled: true, totp: true, recoveryCodesLeft: 9 },
      isPending: false,
    } as never)
    disableTotp.mockImplementationOnce((_: unknown, cb: Callbacks) =>
      cb.onError?.(
        new ApiError(403, 'Confirm', [], '', 'urn:deskdb:problem:reauthentication-required'),
      ),
    )
    reauthenticate.mockImplementation((_: unknown, cb: Callbacks) => cb.onSuccess?.(undefined))
    renderSection()
    expect(screen.getByText('9 of 10 left')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Remove the authenticator app' }))
    expect(screen.getByText('This change needs a recent sign-in.')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()

    // The account has an authenticator app, so a password alone is not offered.
    expect(screen.queryByLabelText('Password')).toBeNull()
    fireEvent.change(screen.getByLabelText('Code from your authenticator app'), {
      target: { value: '123456' },
    })
    act(() => {
      fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    })
    expect(reauthenticate).toHaveBeenCalledWith({ code: '123456' }, expect.anything())
    expect(disableTotp).toHaveBeenCalledTimes(2)
    expect(screen.queryByText('This change needs a recent sign-in.')).toBeNull()
  })

  it('says when the server cannot keep authenticator secrets', () => {
    vi.mocked(twoFactor.useTwoFactor).mockReturnValue({
      data: { ...status, totpAvailable: false },
      isPending: false,
    } as never)
    renderSection()
    expect(screen.queryByRole('button', { name: 'Set up' })).toBeNull()
    expect(screen.getByText(/has no secret key/)).toBeTruthy()
  })
})
