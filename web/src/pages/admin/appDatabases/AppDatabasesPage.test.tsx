import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { type AppDatabaseList, dropAppDatabase, listAppDatabases } from '../../../lib/api/generated'
import { I18nProvider } from '../../../lib/i18n'
import { AppDatabasesPage } from './AppDatabasesPage'

vi.mock('../../../lib/api/generated', () => ({
  listAppDatabases: vi.fn(),
  createAppDatabase: vi.fn(),
  rotateAppDatabasePassword: vi.fn(),
  updateAppDatabase: vi.fn(),
  disableAppDatabase: vi.fn(),
  restoreAppDatabase: vi.fn(),
  dropAppDatabase: vi.fn(),
  updateAdminSettings: vi.fn(),
  listAdminSettings: vi.fn(),
  getPostgresCa: vi.fn(),
}))

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) }) as never

const list: AppDatabaseList = {
  available: true,
  max: 5,
  extensions: [],
  endpoint: {
    enabled: true,
    portPublished: true,
    host: 'db.example.org',
    port: 5432,
    sslMode: 'verify-full',
    tls: true,
    tlsMinVersion: 'TLSv1.3',
    caAvailable: true,
  },
  databases: [
    {
      id: 'd1',
      name: 'shop',
      database: 'app_shop',
      role: 'deskdb_a_x',
      note: '',
      state: 'active',
      connectionLimit: 10,
      sizeLimitBytes: 0,
      sizeBytes: 0,
      createdAt: '2026-01-01T00:00:00Z',
    },
  ],
}

function wrap() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <AppDatabasesPage />
      </I18nProvider>
    </QueryClientProvider>,
  )
}

beforeAll(() => {
  HTMLDialogElement.prototype.showModal ??= function showModal(this: HTMLDialogElement) {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement) {
    this.open = false
    this.dispatchEvent(new Event('close'))
  }
})

beforeEach(() => {
  localStorage.setItem('deskdb_locale', 'en')
  vi.mocked(listAppDatabases).mockImplementation(() => ok(list))
  vi.mocked(dropAppDatabase).mockImplementation(() => ok(list.databases[0]))
})

describe('dropping an app database', () => {
  it('needs its name typed exactly', async () => {
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Delete now' }))
    const dialog = screen.getByRole('dialog')
    const submit = within(dialog).getByRole('button', { name: 'Delete database' })
    const field = within(dialog).getByLabelText('Type app_shop to confirm')
    for (const typed of ['shop', 'app_sho', 'APP_SHOP']) {
      fireEvent.change(field, { target: { value: typed } })
      expect((submit as HTMLButtonElement).disabled).toBe(true)
    }
    expect(dropAppDatabase).not.toHaveBeenCalled()
    fireEvent.change(field, { target: { value: 'app_shop' } })
    fireEvent.click(submit)
    await waitFor(() =>
      expect(dropAppDatabase).toHaveBeenCalledWith({
        path: { databaseId: 'd1' },
        body: { confirmDatabase: 'app_shop' },
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('shows the endpoint as the server reports it', async () => {
    wrap()
    const card = await screen.findByRole('region', { name: 'Postgres endpoint' })
    expect(card.textContent).toContain('db.example.org:5432')
    expect(card.textContent).toContain('TLSv1.3')
  })
})
