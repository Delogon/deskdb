import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  useAdminEmail,
  useAdminJobs,
  useAdminStorage,
  useAdminSystem,
  useJobAction,
  useLogLevels,
  useSendTestEmail,
  useSetLogLevels,
  useUpdateAdminEmail,
} from '../../../lib/api/adminOps'
import { I18nProvider } from '../../../lib/i18n'
import { EmailSection } from './EmailSection'
import { JobsSection } from './JobsSection'
import { StorageSection } from './StorageSection'
import { SystemSection } from './SystemSection'

vi.mock('../../../lib/api/adminOps', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminOps')>()),
  useAdminJobs: vi.fn(),
  useJobAction: vi.fn(),
  useAdminEmail: vi.fn(),
  useUpdateAdminEmail: vi.fn(),
  useSendTestEmail: vi.fn(),
  useAdminStorage: vi.fn(),
  useAdminSystem: vi.fn(),
  useLogLevels: vi.fn(),
  useSetLogLevels: vi.fn(),
}))

const ok = (data: unknown) => ({ data, isPending: false, error: null }) as never
const mutation = (mutate: unknown, data?: unknown) =>
  ({ mutate, data, isPending: false, error: null }) as never

function renderIn(ui: React.ReactNode) {
  return render(<I18nProvider>{ui}</I18nProvider>)
}

describe('JobsSection', () => {
  const act = vi.fn()
  beforeEach(() => {
    act.mockReset()
    vi.mocked(useJobAction).mockReturnValue(mutation(act))
    vi.mocked(useAdminJobs).mockReturnValue(
      ok({
        counts: [
          { kind: 'mail.send', state: 'dead', count: 2 },
          { kind: 'mail.send', state: 'queued', count: 5 },
        ],
        items: [
          {
            id: 'j-1',
            kind: 'mail.send',
            state: 'dead',
            attempts: 40,
            maxAttempts: 40,
            lastError: 'mailbox unknown',
            runAt: '2026-01-01T10:00:00Z',
            createdAt: '2026-01-01T09:00:00Z',
          },
        ],
        total: 1,
      }),
    )
  })

  it('shows counts, errors and attempts, and retries or discards', () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    renderIn(<JobsSection />)
    expect(screen.getByText('mailbox unknown')).toBeTruthy()
    expect(screen.getByText('40 / 40')).toBeTruthy()
    expect(screen.getByText('5')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Retry mail.send job' }))
    expect(act).toHaveBeenCalledWith({ kind: 'retry', id: 'j-1' })
    fireEvent.click(screen.getByRole('button', { name: 'Discard mail.send job' }))
    expect(act).toHaveBeenCalledWith({ kind: 'discard', id: 'j-1' })
  })

  it('does not discard when the admin declines', () => {
    vi.spyOn(window, 'confirm').mockReturnValue(false)
    renderIn(<JobsSection />)
    fireEvent.click(screen.getByRole('button', { name: 'Discard mail.send job' }))
    expect(act).not.toHaveBeenCalled()
  })
})

describe('EmailSection', () => {
  const save = vi.fn()
  const sendTest = vi.fn()
  const settings = {
    host: 'smtp.example.org',
    port: 587,
    tls: 'starttls',
    user: 'mailer',
    from: 'db@example.org',
    passwordSet: true,
    locked: false,
    configured: true,
    canStorePassword: true,
  }
  beforeEach(() => {
    save.mockReset()
    sendTest.mockReset()
    vi.mocked(useUpdateAdminEmail).mockReturnValue(mutation(save))
    vi.mocked(useSendTestEmail).mockReturnValue(mutation(sendTest))
  })

  it('saves the form and sends a password only when one is typed', () => {
    vi.mocked(useAdminEmail).mockReturnValue(ok(settings))
    renderIn(<EmailSection />)
    fireEvent.change(screen.getByLabelText('SMTP server'), {
      target: { value: 'mail.example.org' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[0]?.[0]).toEqual({
      host: 'mail.example.org',
      port: 587,
      tls: 'starttls',
      user: 'mailer',
      from: 'db@example.org',
    })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'new-secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[1]?.[0].password).toBe('new-secret')
  })

  it('sends a test message to any address', () => {
    vi.mocked(useAdminEmail).mockReturnValue(ok(settings))
    renderIn(<EmailSection />)
    fireEvent.change(screen.getByLabelText('Send to'), { target: { value: 'x@elsewhere.example' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send test' }))
    expect(sendTest).toHaveBeenCalledWith({ to: 'x@elsewhere.example', lang: 'en' })
  })

  it('is read-only while the environment sets the server', () => {
    vi.mocked(useAdminEmail).mockReturnValue(
      ok({ ...settings, locked: true, env: 'DESKDB_SMTP_HOST' }),
    )
    renderIn(<EmailSection />)
    expect(screen.getByText(/DESKDB_SMTP_HOST/)).toBeTruthy()
    expect((screen.getByLabelText('SMTP server') as HTMLInputElement).matches(':disabled')).toBe(
      true,
    )
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
  })
})

describe('StorageSection', () => {
  it('lists database size, workspaces and the largest bases', () => {
    vi.mocked(useAdminStorage).mockReturnValue(
      ok({
        databaseBytes: 5 * 1024 * 1024,
        workspaceTotal: 1,
        workspaces: [
          { id: 'w', name: 'Home', bases: 2, dataBytes: 2048, attachmentBytes: 3 * 1024 * 1024 },
        ],
        largestBases: [
          {
            id: 'b',
            name: 'Big base',
            workspaceId: 'w',
            workspaceName: 'Home',
            trashed: false,
            dataBytes: 2048,
          },
        ],
      }),
    )
    renderIn(<StorageSection />)
    expect(screen.getByText('5 MB')).toBeTruthy()
    const row = screen.getAllByRole('row', { name: /Home/ })[0] as HTMLElement
    expect(within(row).getByText('3 MB')).toBeTruthy()
    expect(screen.getByRole('rowheader', { name: 'Big base' })).toBeTruthy()
  })
})

describe('SystemSection', () => {
  const setLevels = vi.fn()
  beforeEach(() => {
    setLevels.mockReset()
    vi.mocked(useSetLogLevels).mockReturnValue(mutation(setLevels))
    vi.mocked(useLogLevels).mockReturnValue(
      ok({
        global: 'info',
        start: 'info',
        modules: [
          { name: 'jobs', level: 'info', own: false },
          { name: 'mail', level: 'debug', own: true },
        ],
      }),
    )
    vi.mocked(useAdminSystem).mockReturnValue(
      ok({
        version: '1.2.3',
        commit: 'abcdef0123456789',
        goVersion: 'go1.27.4',
        postgresVersion: '18.1',
        backupTools: { ok: true, clientMajor: 19, serverMajor: 19 },
        profile: 'mini',
        startedAt: '2026-01-01T00:00:00Z',
        uptimeSeconds: 90061,
        config: [
          { key: 'metricsToken', value: 'REDACTED', secret: true },
          { key: 'addr', value: ':8080', secret: false },
        ],
      }),
    )
  })

  it('shows facts and the masked configuration', () => {
    renderIn(<SystemSection />)
    expect(screen.getByText('1.2.3')).toBeTruthy()
    expect(screen.getByText('abcdef012345')).toBeTruthy()
    expect(screen.getByText('go1.27.4')).toBeTruthy()
    expect(screen.getByText('1d 1h 1m')).toBeTruthy()
    expect(screen.getByText('REDACTED')).toBeTruthy()
    expect(screen.getByText('pg_dump 19 for PostgreSQL 19')).toBeTruthy()
  })

  it('shows why the backup tools cannot be used', () => {
    vi.mocked(useAdminSystem).mockReturnValue(
      ok({
        version: '1.2.3',
        goVersion: 'go1.27.4',
        postgresVersion: '19.1',
        backupTools: { ok: false, problem: 'pg_dump not found in PATH' },
        profile: 'mini',
        startedAt: '2026-01-01T00:00:00Z',
        uptimeSeconds: 60,
        config: [],
      }),
    )
    renderIn(<SystemSection />)
    expect(screen.getByText('pg_dump not found in PATH')).toBeTruthy()
  })

  it('changes the global level and a module level', () => {
    renderIn(<SystemSection />)
    fireEvent.change(screen.getByLabelText('Everything else'), { target: { value: 'debug' } })
    expect(setLevels.mock.calls[0]?.[0]).toEqual({ global: 'debug' })
    fireEvent.change(screen.getByLabelText('jobs'), { target: { value: 'error' } })
    expect(setLevels.mock.calls[1]?.[0]).toEqual({ modules: { jobs: 'error' } })
    fireEvent.change(screen.getByLabelText('mail'), { target: { value: '' } })
    expect(setLevels.mock.calls[2]?.[0]).toEqual({ modules: { mail: '' } })
  })
})
