import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type AppDatabase,
  type AppDatabaseList,
  dropAppDatabase,
  listAppDatabaseBackups,
  listAppDatabases,
  restoreAppDatabaseBackup,
  startAppDatabaseEmpty,
  updateAdminSettings,
} from '../../../lib/api/generated'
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
  listAppDatabaseBackups: vi.fn(),
  restoreAppDatabaseBackup: vi.fn(),
  startAppDatabaseEmpty: vi.fn(),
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
    logins: 3,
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

const withDatabase = (change: Partial<AppDatabase>) =>
  vi
    .mocked(listAppDatabases)
    .mockImplementation(() =>
      ok({ ...list, databases: [{ ...(list.databases[0] as AppDatabase), ...change }] }),
    )

const archives = [
  { id: 'b2', kind: 'instance', finishedAt: '2026-03-02T00:00:00Z', name: 'new.tar', sizeBytes: 9 },
  { id: 'b1', kind: 'final', finishedAt: '2026-03-01T00:00:00Z', name: 'old.tar', sizeBytes: 9 },
]

function typeAndSubmit(submitName: string) {
  const dialog = screen.getByRole('dialog')
  const submit = within(dialog).getByRole('button', { name: submitName })
  expect((submit as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText('Type app_shop to confirm'), {
    target: { value: 'app_shop' },
  })
  fireEvent.click(submit)
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(listAppDatabaseBackups).mockImplementation(() => ok({ archives }))
  vi.mocked(restoreAppDatabaseBackup).mockImplementation(() => ok(list.databases[0]))
  vi.mocked(startAppDatabaseEmpty).mockImplementation(() => ok(list.databases[0]))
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

  it('asks before the logins are switched off, saying how many it shuts out', async () => {
    vi.mocked(updateAdminSettings).mockImplementation(() => ok({}))
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Switch off logins' }))
    expect(screen.getByRole('alert').textContent).toMatch(/can no longer sign in: 3\./)
    expect(updateAdminSettings).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Yes, continue' }))
    await waitFor(() => expect(updateAdminSettings).toHaveBeenCalled())
  })

  it('shows the endpoint as the server reports it', async () => {
    wrap()
    const card = await screen.findByRole('region', { name: 'Postgres endpoint' })
    expect(card.textContent).toContain('db.example.org:5432')
    expect(card.textContent).toContain('TLSv1.3')
  })
})

describe('restoring an app database', () => {
  it('lists its backups and sends the chosen one with the typed name', async () => {
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Restore from backup' }))
    fireEvent.click(await screen.findByRole('radio', { name: /old\.tar/ }))
    expect(listAppDatabaseBackups).toHaveBeenCalledWith({ query: { name: 'shop' } })
    typeAndSubmit('Restore database')
    await waitFor(() =>
      expect(restoreAppDatabaseBackup).toHaveBeenCalledWith({
        path: { databaseId: 'd1' },
        body: { backupId: 'b1', confirmDatabase: 'app_shop' },
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('cannot be submitted when no backup holds the database', async () => {
    vi.mocked(listAppDatabaseBackups).mockImplementation(() => ok({ archives: [] }))
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Restore from backup' }))
    await screen.findByText('No stored backup holds app_shop.')
    fireEvent.change(screen.getByLabelText('Type app_shop to confirm'), {
      target: { value: 'app_shop' },
    })
    const submit = screen.getByRole('button', { name: 'Restore database' })
    expect((submit as HTMLButtonElement).disabled).toBe(true)
  })

  it('shows how the last restore ended', async () => {
    withDatabase({
      restoreState: 'failed',
      restoreError: 'checksum mismatch',
      restoreAt: '2026-03-03T00:00:00Z',
    })
    wrap()
    expect((await screen.findByText(/checksum mismatch/)).getAttribute('role')).toBe('status')
  })

  it('asks again while a restore runs', async () => {
    withDatabase({ restoreState: 'running', restoreAt: '2026-03-03T00:00:00Z' })
    wrap()
    const button = await screen.findByRole('button', { name: 'Restore from backup' })
    expect(button.getAttribute('aria-disabled')).toBe('true')
    await waitFor(() => expect(vi.mocked(listAppDatabases).mock.calls.length).toBeGreaterThan(1), {
      timeout: 4000,
    })
  })
})

describe('a database that is missing on the server', () => {
  it('can be started empty, and offers no new password', async () => {
    withDatabase({ missing: true, state: 'failed' })
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Start empty' }))
    expect(screen.queryByRole('button', { name: 'New password' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
    typeAndSubmit('Start with an empty database')
    await waitFor(() =>
      expect(startAppDatabaseEmpty).toHaveBeenCalledWith({
        path: { databaseId: 'd1' },
        body: { confirmDatabase: 'app_shop' },
      }),
    )
  })
})

describe('a deletion whose last backup fails', () => {
  it('can go on without it', async () => {
    withDatabase({ state: 'dropping', error: 'the last backup failed: disk full' })
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'Delete without a last backup' }))
    typeAndSubmit('Delete without backup')
    await waitFor(() =>
      expect(dropAppDatabase).toHaveBeenCalledWith({
        path: { databaseId: 'd1' },
        body: { confirmDatabase: 'app_shop', skipBackup: true },
      }),
    )
  })

  it('offers it only while there is an error', async () => {
    withDatabase({ state: 'dropping' })
    wrap()
    await screen.findByText('Being deleted')
    expect(screen.queryByRole('button', { name: 'Delete without a last backup' })).toBeNull()
  })
})
