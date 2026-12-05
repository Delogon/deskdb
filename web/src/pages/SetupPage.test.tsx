import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useCompleteSetup } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { SetupPage } from './SetupPage'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))
vi.mock('../lib/api/queries', () => ({ useCompleteSetup: vi.fn() }))
vi.mock('../components/RecoveryKit', () => ({
  RecoveryKit: ({ onConfirmed }: { onConfirmed: () => void }) => (
    <button type="button" onClick={onConfirmed}>
      kit step
    </button>
  ),
}))

const complete = vi.fn()

function fillAndSubmit() {
  fireEvent.change(screen.getByLabelText(/setup token/i), { target: { value: 'setup_x' } })
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Ada' } })
  fireEvent.change(screen.getByLabelText('Email address'), { target: { value: 'ada@example.org' } })
  fireEvent.change(screen.getByLabelText('Password'), {
    target: { value: 'correct horse battery' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Create admin account' }))
}

describe('SetupPage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    navigate.mockReset()
    complete.mockReset()
    vi.mocked(useCompleteSetup).mockReturnValue({
      mutateAsync: complete,
      isPending: false,
      error: null,
    } as never)
  })

  it('does not finish setup until the recovery kit is confirmed', async () => {
    complete.mockResolvedValue({})
    render(
      <I18nProvider>
        <SetupPage />
      </I18nProvider>,
    )
    fillAndSubmit()
    const step = await screen.findByRole('button', { name: 'kit step' })
    // The account exists, but the page has not moved on.
    expect(navigate).not.toHaveBeenCalled()
    fireEvent.click(step)
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/' }))
  })

  it('stays on the form when the account cannot be created', async () => {
    complete.mockRejectedValue(new Error('bad token'))
    render(
      <I18nProvider>
        <SetupPage />
      </I18nProvider>,
    )
    fillAndSubmit()
    await waitFor(() => expect(complete).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: 'kit step' })).toBeNull()
    expect(navigate).not.toHaveBeenCalled()
  })
})
