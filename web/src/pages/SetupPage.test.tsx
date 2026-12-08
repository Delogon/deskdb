import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api/errors'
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

vi.mock('../components/EnrolSecondFactor', () => ({
  EnrolSecondFactor: ({ onDone }: { onDone: () => void }) => (
    <button type="button" onClick={onDone}>
      factor step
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

  it('sets up a second factor before the recovery kit, and only then finishes', async () => {
    complete.mockResolvedValue({})
    render(
      <I18nProvider>
        <SetupPage />
      </I18nProvider>,
    )
    fillAndSubmit()
    const factor = await screen.findByRole('button', { name: 'factor step' })
    // The account exists, but the kit is not shown yet and the page has not moved on.
    expect(screen.getByRole('heading', { name: 'Protect the admin account' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'kit step' })).toBeNull()
    expect(navigate).not.toHaveBeenCalled()
    fireEvent.click(factor)
    const step = await screen.findByRole('button', { name: 'kit step' })
    expect(navigate).not.toHaveBeenCalled()
    fireEvent.click(step)
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/' }))
  })

  it('says in words that a common password was refused', async () => {
    vi.mocked(useCompleteSetup).mockReturnValue({
      mutateAsync: complete,
      isPending: false,
      error: new ApiError(422, 'server words', [], '', 'urn:deskdb:problem:common-password'),
    } as never)
    render(
      <I18nProvider>
        <SetupPage />
      </I18nProvider>,
    )
    expect((await screen.findByRole('alert')).textContent).toContain('one of the most common')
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

  it('shows the step counter, progress dots, and the password rule', async () => {
    complete.mockResolvedValue({})
    render(
      <I18nProvider>
        <SetupPage />
      </I18nProvider>,
    )
    expect(screen.getByText('Step 1 of 3')).toBeTruthy()
    expect(screen.getAllByTestId('setup-dot')).toHaveLength(3)
    const rule = screen.getByText('Use at least 12 characters.')
    expect(screen.getByLabelText('Password').getAttribute('aria-describedby')).toBe(rule.id)
    fillAndSubmit()
    await screen.findByRole('button', { name: 'factor step' })
    expect(screen.getByText('Step 2 of 3')).toBeTruthy()
  })
})
