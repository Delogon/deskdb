import { fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useVerifySignUp } from '../lib/api/admin'
import { I18nProvider } from '../lib/i18n'
import { VerifySignUpPage } from './VerifySignUpPage'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}))
vi.mock('../lib/api/admin', () => ({
  useVerifySignUp: vi.fn(),
  resetTokenFromLocation: () => 'signup_token',
}))

const mutate = vi.fn()

function state(over: Partial<ReturnType<typeof useVerifySignUp>>) {
  vi.mocked(useVerifySignUp).mockReturnValue({
    mutate,
    isPending: false,
    isSuccess: false,
    error: null,
    ...over,
  } as unknown as ReturnType<typeof useVerifySignUp>)
}

describe('VerifySignUpPage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('creates nothing until the button is pressed', () => {
    state({})
    render(
      <I18nProvider>
        <VerifySignUpPage />
      </I18nProvider>,
    )
    expect(mutate).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm and create account' }))
    expect(mutate).toHaveBeenCalledWith('signup_token')
  })

  it('says when the account is ready', () => {
    state({ isSuccess: true })
    render(
      <I18nProvider>
        <VerifySignUpPage />
      </I18nProvider>,
    )
    expect(screen.getByRole('status').textContent).toContain('Your account is ready')
  })
})
