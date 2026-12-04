import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type InstanceSetting,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { I18nProvider } from '../../../lib/i18n'
import { RegistrationSection } from './RegistrationSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminSettings: vi.fn(),
  useUpdateAdminSettings: vi.fn(),
}))

const mutate = vi.fn()

function setting(
  key: string,
  value: unknown,
  extra: Partial<InstanceSetting> = {},
): InstanceSetting {
  return { key, value, default: value, kind: 'string', locked: false, description: '', ...extra }
}

function setup(mode: string, domains: string[], locked: Partial<InstanceSetting> = {}) {
  vi.mocked(useAdminSettings).mockReturnValue({
    data: [
      setting('registration.mode', mode, { kind: 'enum', ...locked }),
      setting('registration.domains', domains, { kind: 'strings', ...locked }),
    ],
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useUpdateAdminSettings).mockReturnValue({
    mutate,
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <RegistrationSection />
    </I18nProvider>,
  )
}

describe('RegistrationSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('shows the current policy; closed is the default', () => {
    setup('closed', [])
    expect((screen.getByRole('radio', { name: /Closed/ }) as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText('E-mail domains') as HTMLTextAreaElement).disabled).toBe(true)
  })

  it('stores open registration', () => {
    setup('closed', [])
    fireEvent.click(screen.getByRole('radio', { name: /^OpenAnyone|^Open Anyone/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(mutate).toHaveBeenCalledWith(
      { 'registration.mode': 'open', 'registration.domains': [] },
      expect.anything(),
    )
  })

  it('stores the listed domains, one per line', () => {
    setup('closed', [])
    fireEvent.click(screen.getByRole('radio', { name: /listed e-mail domains/ }))
    fireEvent.change(screen.getByLabelText('E-mail domains'), {
      target: { value: 'example.org\n@example.com, example.net' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(mutate).toHaveBeenCalledWith(
      {
        'registration.mode': 'domains',
        'registration.domains': ['example.org', '@example.com', 'example.net'],
      },
      expect.anything(),
    )
  })

  it('cannot change what the environment sets, and says where to change it', () => {
    setup('domains', ['example.org'], { locked: true, env: 'DESKDB_SSO_ALLOWED_DOMAINS' })
    expect(screen.getByRole('radio', { name: /Closed/ }).matches(':disabled')).toBe(true)
    expect(screen.getAllByText(/DESKDB_SSO_ALLOWED_DOMAINS/).length).toBeGreaterThan(0)
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })
})
