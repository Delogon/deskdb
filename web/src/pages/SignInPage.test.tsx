import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useProxySignIn, useSignInOptions } from '../lib/api/identities'
import { useSignIn } from '../lib/api/queries'
import { useCompleteSignIn, usePasskeySignIn, usePendingSignIn } from '../lib/api/twoFactor'
import { I18nProvider } from '../lib/i18n'
import { SignInPage } from './SignInPage'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))
vi.mock('../lib/api/queries', () => ({ useSignIn: vi.fn() }))
vi.mock('../lib/api/admin', () => ({
  useRegistration: () => ({ data: { mode: 'closed', passwordSignUp: false } }),
}))
vi.mock('../lib/api/identities', () => ({ useSignInOptions: vi.fn(), useProxySignIn: vi.fn() }))
vi.mock('../lib/api/twoFactor', () => ({
  useCompleteSignIn: vi.fn(),
  usePasskeySignIn: vi.fn(),
  usePendingSignIn: vi.fn(),
}))

type Callbacks = { onSuccess?: (value: unknown) => void; onError?: (error: unknown) => void }

const signIn = vi.fn()
const complete = vi.fn()

function renderPage() {
  render(
    <I18nProvider>
      <SignInPage />
    </I18nProvider>,
  )
}

describe('SignInPage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    navigate.mockReset()
    signIn.mockReset()
    complete.mockReset()
    vi.mocked(useSignIn).mockReturnValue({
      mutateAsync: signIn,
      isPending: false,
      error: null,
      reset: vi.fn(),
    } as never)
    vi.mocked(useSignInOptions).mockReturnValue({ data: { providers: [], proxy: false } } as never)
    vi.mocked(useProxySignIn).mockReturnValue({
      mutate: vi.fn(),
      isPending: false,
      error: null,
      reset: vi.fn(),
    } as never)
    vi.mocked(usePasskeySignIn).mockReturnValue({
      mutate: vi.fn(),
      isPending: false,
      error: null,
    } as never)
    vi.mocked(usePendingSignIn).mockReturnValue({
      data: { methods: ['totp', 'recovery_code'] },
      error: null,
    } as never)
    vi.mocked(useCompleteSignIn).mockReturnValue({
      mutate: complete,
      isPending: false,
      error: null,
      reset: vi.fn(),
    } as never)
  })

  it('asks for the second factor after the password', async () => {
    signIn.mockResolvedValue({ status: 'second_factor_required', secondFactor: { methods: [] } })
    complete.mockImplementation((_: unknown, cb: Callbacks) => cb.onSuccess?.({}))
    renderPage()
    fireEvent.change(screen.getByLabelText('Email address'), {
      target: { value: 'ada@example.org' },
    })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'secret-password' } })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))

    const field = await screen.findByLabelText('Code from your authenticator app')
    expect(navigate).not.toHaveBeenCalled()
    fireEvent.change(field, { target: { value: '123 456' } })
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(complete).toHaveBeenCalledWith({ code: '123 456' }, expect.anything())
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/' }))
  })

  it('takes a recovery code instead', async () => {
    window.history.replaceState(null, '', '/sign-in?step=second-factor')
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: 'Use a recovery code' }))
    fireEvent.change(screen.getByLabelText('Recovery code'), {
      target: { value: 'aaaa-bbbb-cccc-dddd' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(complete).toHaveBeenCalledWith(
      { recoveryCode: 'aaaa-bbbb-cccc-dddd' },
      expect.anything(),
    )
    expect(window.location.search).toBe('')

    fireEvent.click(screen.getByRole('button', { name: 'Start over' }))
    expect(screen.getByLabelText('Email address')).toBeTruthy()
  })
})
