import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type ExtensionInfo, useAdminExtensions } from '../../../lib/api/adminExtensions'
import { I18nProvider } from '../../../lib/i18n'
import { ExtensionsSection } from './ExtensionsSection'

const mutate = vi.fn()
vi.mock('../../../lib/api/adminExtensions', () => ({ useAdminExtensions: vi.fn() }))
vi.mock('../../../lib/api/admin', () => ({
  settingValue: (items: { key: string; value: unknown }[], key: string) =>
    items.find((s) => s.key === key)?.value,
  useAdminSettings: () => ({ data: [{ key: 'extensions.vector', value: 'auto', locked: false }] }),
  useUpdateAdminSettings: () => ({ mutate, isPending: false, error: null }),
}))
vi.mock('../../../components/Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))

function info(extra: Partial<ExtensionInfo> = {}): ExtensionInfo {
  return {
    name: 'vector',
    state: 'available',
    version: '',
    availableVersion: '0.8.7',
    minVersion: '0.8.0',
    schema: '',
    mode: 'auto',
    usable: false,
    problem: 'refused',
    reason: 'DeskDB owner role may not create the extension (permission denied).',
    sql: [
      'CREATE SCHEMA IF NOT EXISTS deskdb_ext;',
      'CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;',
      'GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app;',
    ],
    updateAvailable: false,
    ...extra,
  }
}

function setup(data: ExtensionInfo, locale = 'en') {
  localStorage.setItem('deskdb_locale', locale)
  vi.mocked(useAdminExtensions).mockReturnValue({ data: [data], isPending: false } as never)
  return render(
    <I18nProvider>
      <ExtensionsSection />
    </I18nProvider>,
  )
}

describe('ExtensionsSection', () => {
  beforeEach(() => mutate.mockReset())

  it('shows the SQL line for a database administrator where creation was refused', () => {
    setup(info())
    expect(
      screen.getByText(/CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;/),
    ).toBeTruthy()
    expect(screen.getByText(/permission denied/i)).toBeTruthy()
  })

  it('says it is usable when the extension is ready', () => {
    setup(
      info({ state: 'ready', version: '0.8.7', usable: true, problem: '', reason: '', sql: [] }),
    )
    expect(screen.getByText('Ready for use')).toBeTruthy()
    expect(screen.queryByText(/CREATE EXTENSION/)).toBeNull()
  })

  it('names the versions when the extension is too old', () => {
    setup(info({ state: 'ready', version: '0.6.0', problem: 'too_old', sql: [], reason: 'old' }))
    expect(screen.getAllByText(/0\.6\.0/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/0\.8\.0/).length).toBeGreaterThan(0)
  })

  it('is in German too', async () => {
    setup(info(), 'de')
    expect(await screen.findByText('pgvector (Suche nach Bedeutung)')).toBeTruthy()
  })

  it('switches the setting off', () => {
    setup(info())
    fireEvent.change(screen.getByLabelText(/Create pgvector/i), { target: { value: 'off' } })
    expect(mutate).toHaveBeenCalledWith({ 'extensions.vector': 'off' }, expect.anything())
  })
})
