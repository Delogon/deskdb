import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../../lib/i18n'
import { SecuritySection } from './SecuritySection'

const mutate = vi.fn()
const items = [
  { key: 'security.admin_second_factor', value: true, locked: false },
  { key: 'security.admin_session_idle_hours', value: 12, locked: false },
  { key: 'security.breached_password_check', value: false, locked: false },
  { key: 'security.contact', value: '', locked: false },
  { key: 'security.preferred_languages', value: [], locked: false },
]
vi.mock('../../../lib/api/admin', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useAdminSettings: () => ({ isPending: false, error: null, data: items }),
  useUpdateAdminSettings: () => ({ mutate, isPending: false, error: null }),
}))
vi.mock('../../../components/Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))

describe('SecuritySection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('shows the defaults and saves the contact and the breach check', async () => {
    render(
      <I18nProvider>
        <SecuritySection />
      </I18nProvider>,
    )
    expect(
      (screen.getByLabelText(/Idle timeout of admin sessions/) as HTMLInputElement).value,
    ).toBe('12')
    expect(
      (screen.getByLabelText(/Instance admins must use a second factor/) as HTMLInputElement)
        .checked,
    ).toBe(true)
    expect(
      (screen.getByLabelText(/Check new passwords against known data breaches/) as HTMLInputElement)
        .checked,
    ).toBe(false)
    expect(screen.queryByRole('link', { name: 'Open security.txt' })).toBeNull()

    fireEvent.click(screen.getByLabelText(/Check new passwords against known data breaches/))
    fireEvent.change(screen.getByLabelText('Security contact'), {
      target: { value: ' security@example.org ' },
    })
    fireEvent.change(screen.getByLabelText('Languages the contact reads'), {
      target: { value: 'en, de' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(mutate).toHaveBeenCalled())
    expect(mutate.mock.calls[0]?.[0]).toEqual({
      'security.admin_second_factor': true,
      'security.admin_session_idle_hours': 12,
      'security.breached_password_check': true,
      'security.contact': 'security@example.org',
      'security.preferred_languages': ['en', 'de'],
    })
  })
})
