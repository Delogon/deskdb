import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type InstanceSetting,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { I18nProvider } from '../../../lib/i18n'
import { AgentsSection, mcpAddress } from './AgentsSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminSettings: vi.fn(),
  useUpdateAdminSettings: vi.fn(),
}))

const mutate = vi.fn()

function setup(value: boolean, extra: Partial<InstanceSetting> = {}) {
  vi.mocked(useAdminSettings).mockReturnValue({
    data: [
      {
        key: 'mcp.enabled',
        value,
        default: false,
        kind: 'bool',
        locked: false,
        description: '',
        ...extra,
      },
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
      <AgentsSection />
    </I18nProvider>,
  )
}

describe('AgentsSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('is off by default and shows the address and what turning it on exposes', () => {
    setup(false)
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(false)
    expect((screen.getByLabelText('Address for AI clients') as HTMLInputElement).value).toBe(
      `${window.location.origin}/mcp`,
    )
    expect(screen.getByText(/opens the address below to anyone holding an API token/)).toBeTruthy()
    expect(screen.getByText('Not available while the switch is off.')).toBeTruthy()
  })

  it('stores the switch', () => {
    setup(false)
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(mutate).toHaveBeenCalledWith({ 'mcp.enabled': true }, expect.anything())
  })

  it('cannot be changed while the environment sets it', () => {
    setup(true, { locked: true, env: 'DESKDB_MCP_ENABLED' })
    expect((screen.getByRole('checkbox') as HTMLInputElement).disabled).toBe(true)
    expect(screen.getByText(/DESKDB_MCP_ENABLED/)).toBeTruthy()
  })

  it('builds the address from the origin', () => {
    expect(mcpAddress('https://db.example.org/')).toBe('https://db.example.org/mcp')
  })
})
