import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ToastProvider } from '../../../components/Toast'
import {
  type BackupOverview,
  useAdminBackups,
  useDownloadLink,
  useRestoreCommand,
  useStartBackup,
  useUpdateBackupSettings,
} from '../../../lib/api/adminBackups'
import { I18nProvider } from '../../../lib/i18n'
import { BackupsSection } from './BackupsSection'

// M5-S12: the point-in-time recovery panel has its own test (PitrPanel.test.tsx).
vi.mock('./PitrPanel', () => ({ PitrPanel: () => null }))

vi.mock('../../../lib/api/adminBackups', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminBackups')>()),
  useAdminBackups: vi.fn(),
  useUpdateBackupSettings: vi.fn(),
  useStartBackup: vi.fn(),
  useRestoreCommand: vi.fn(),
  useDownloadLink: vi.fn(),
}))

const mutation = (mutate: unknown, data?: unknown) =>
  ({ mutate, data, isPending: false, error: null }) as never

function overview(over: Partial<BackupOverview> = {}): BackupOverview {
  return {
    settings: {
      schedule: '15 3 * * *',
      target: 'local',
      localDir: '',
      s3Bucket: '',
      s3Endpoint: '',
      s3Region: '',
      s3Prefix: '',
      keepLast: 7,
      keepDaily: 0,
      keepWeekly: 0,
      keepMonthly: 0,
      encryption: 'none',
      s3AccessKeyIdSet: false,
      s3SecretAccessKeySet: false,
      passphraseSet: false,
    },
    locked: {},
    defaultDir: '/data/backups',
    canStoreSecrets: true,
    nextRunAt: '2030-01-02T03:15:00Z',
    targets: [],
    targetKinds: [],
    runs: [
      {
        id: 'r-2',
        trigger: 'scheduled',
        status: 'failed',
        target: 'local',
        name: '',
        location: '',
        encryption: 'none',
        attempts: 3,
        error: 'disk full',
        warning: '',
        createdAt: '2030-01-01T03:15:00Z',
        downloadable: false,
        copies: [],
        sha256: '',
      },
      {
        id: 'r-1',
        trigger: 'manual',
        status: 'succeeded',
        target: 'local',
        name: 'deskdb-backup-1.tar.gz',
        location: '/data/backups/deskdb-backup-1.tar.gz',
        encryption: 'passphrase',
        sizeBytes: 2_621_440,
        attempts: 1,
        error: '',
        warning: '',
        createdAt: '2029-12-31T03:15:00Z',
        downloadable: true,
        copies: [],
        sha256: 'abc',
      },
    ],
    ...over,
  } as BackupOverview
}

function renderSection() {
  return render(
    <I18nProvider>
      <ToastProvider>
        <BackupsSection />
      </ToastProvider>
    </I18nProvider>,
  )
}

describe('BackupsSection', () => {
  const start = vi.fn()
  const save = vi.fn()
  const command = vi.fn()
  const link = vi.fn()
  beforeEach(() => {
    for (const f of [start, save, command, link]) f.mockReset()
    vi.mocked(useStartBackup).mockReturnValue(mutation(start))
    vi.mocked(useUpdateBackupSettings).mockReturnValue(mutation(save))
    vi.mocked(useRestoreCommand).mockReturnValue(mutation(command))
    vi.mocked(useDownloadLink).mockReturnValue(mutation(link))
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview(),
      isPending: false,
      error: null,
    } as never)
  })

  it('lists the runs with their result, size and error', () => {
    renderSection()
    const table = screen.getByRole('table')
    expect(within(table).getByText('disk full')).toBeTruthy()
    expect(within(table).getByText('2.5 MiB')).toBeTruthy()
    expect(within(table).getByText('/data/backups/deskdb-backup-1.tar.gz')).toBeTruthy()
    expect(within(table).getByText('encrypted')).toBeTruthy()
  })

  it('tells an upgraded instance that the default schedule is on, and not others', () => {
    renderSection()
    expect(screen.queryByRole('status')).toBeNull()
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview({
        defaultSchedule: {
          schedule: '17 2 * * *',
          localTime: '03:17',
          timeZone: 'CET',
          upgraded: true,
        },
      }),
      isPending: false,
      error: null,
    } as never)
    const { unmount } = renderSection()
    expect(screen.getByRole('status').textContent).toMatch(/03:17 \(CET\)/)
    unmount()
    // A new instance has the default too, but nothing changed for it to be told about.
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview({
        defaultSchedule: {
          schedule: '17 2 * * *',
          localTime: '03:17',
          timeZone: 'CET',
          upgraded: false,
        },
      }),
      isPending: false,
      error: null,
    } as never)
    renderSection()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('offers the recovery key and warns about no encryption', () => {
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview({ settings: { ...overview().settings, encryption: 'recovery_key' } }),
      isPending: false,
      error: null,
    } as never)
    renderSection()
    const select = screen.getByLabelText('Encryption') as HTMLSelectElement
    expect(select.value).toBe('recovery_key')
    expect(screen.getByText(/recovery kit/i)).toBeTruthy()
    fireEvent.change(select, { target: { value: 'none' } })
    expect(screen.getByText(/written unencrypted/i)).toBeTruthy()
  })

  it('starts a backup and disables the button while one is running', () => {
    const { unmount } = renderSection()
    fireEvent.click(screen.getByRole('button', { name: 'Back up now' }))
    expect(start).toHaveBeenCalledTimes(1)
    unmount()

    const running = overview()
    running.runs[0] = { ...running.runs[0], status: 'running' } as never
    vi.mocked(useAdminBackups).mockReturnValue({
      data: running,
      isPending: false,
      error: null,
    } as never)
    renderSection()
    expect(
      (screen.getByRole('button', { name: /backup is running/i }) as HTMLInputElement).disabled,
    ).toBe(true)
  })

  it('saves the form, sending a secret only when one was typed', () => {
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview({
        settings: { ...overview().settings, target: 's3', s3Bucket: 'b', s3AccessKeyIdSet: true },
      }),
      isPending: false,
      error: null,
    } as never)
    renderSection()
    fireEvent.change(screen.getByLabelText('Folder in the bucket'), {
      target: { value: 'nightly' },
    })
    fireEvent.change(screen.getByLabelText('Secret access key'), { target: { value: 'sek' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    const body = save.mock.calls[0]?.[0]
    expect(body).toMatchObject({
      target: 's3',
      s3Bucket: 'b',
      s3Prefix: 'nightly',
      s3SecretAccessKey: 'sek',
      keepLast: 7,
    })
    expect(body.s3AccessKeyId).toBeUndefined()
    expect(body.passphrase).toBeUndefined()
  })

  it('shows what the environment sets and leaves it alone', () => {
    vi.mocked(useAdminBackups).mockReturnValue({
      data: overview({
        locked: { schedule: 'DESKDB_BACKUP_SCHEDULE', keepLast: 'DESKDB_BACKUP_KEEP_LAST' },
      }),
      isPending: false,
      error: null,
    } as never)
    renderSection()
    expect((screen.getByLabelText('Schedule') as HTMLInputElement).disabled).toBe(true)
    expect((screen.getByLabelText('Newest') as HTMLInputElement).disabled).toBe(true)
    expect(screen.getAllByText(/DESKDB_BACKUP_SCHEDULE/).length).toBeGreaterThan(0)
    expect(
      (screen.getByLabelText('Newest', { selector: 'input' }) as HTMLInputElement).disabled,
    ).toBe(true)
  })

  it('shows the restore command and downloads a local archive', () => {
    command.mockImplementation((_id: string, opts: { onSuccess: () => void }) => opts.onSuccess())
    vi.mocked(useRestoreCommand).mockReturnValue(
      mutation(command, {
        command: 'deskdb restore --passphrase-file /path/to/passphrase.txt /x',
        encryption: 'passphrase',
      }),
    )
    renderSection()
    fireEvent.click(
      screen.getByRole('button', { name: 'Restore command for deskdb-backup-1.tar.gz' }),
    )
    expect(command).toHaveBeenCalledWith('r-1', expect.anything())
    expect(screen.getByText(/deskdb restore --passphrase-file/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Download deskdb-backup-1.tar.gz' }))
    expect(link).toHaveBeenCalledWith('r-1', expect.anything())
  })
})
