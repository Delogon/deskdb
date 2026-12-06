import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type PitrStatus, restoreCommandFor, usePitrStatus } from '../../../lib/api/adminPitr'
import { I18nProvider } from '../../../lib/i18n'
import { loadMessages } from '../../../locales'
import { PitrPanel } from './PitrPanel'

vi.mock('../../../lib/api/adminPitr', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminPitr')>()),
  usePitrStatus: vi.fn(),
}))

function status(over: Partial<PitrStatus> = {}): PitrStatus {
  return {
    mode: 'shipping',
    archiver: {
      archiveMode: 'on',
      archiveTimeout: '1min',
      walLevel: 'replica',
      archivedCount: 12,
      failedCount: 0,
    },
    replication: true,
    localOnly: false,
    targets: [
      {
        key: 'primary-s3',
        label: 'S3 (primary)',
        kind: 's3',
        offsite: true,
        current: true,
        window: { from: '2026-03-01T03:11:00Z', to: '2026-03-04T09:11:00Z' },
      },
    ],
    encryption: 'recovery_key',
    keepChains: 2,
    paused: false,
    spoolBytes: 0,
    spoolCapBytes: 2 << 30,
    spoolFiles: 0,
    archiveLagSeconds: 30,
    lastShippedAt: '2026-03-04T09:11:00Z',
    ranges: [{ from: '2026-03-01T03:11:00Z', to: '2026-03-04T09:11:00Z' }],
    window: { from: '2026-03-01T03:11:00Z', to: '2026-03-04T09:11:00Z' },
    baseBackups: [
      {
        id: 'b1',
        label: 'deskdb-b1',
        trigger: 'weekly',
        status: 'done',
        verify: 'ok',
        startedAt: '2026-03-01T03:10:00Z',
        finishedAt: '2026-03-01T03:11:00Z',
        sizeBytes: 28 << 20,
      },
    ],
    gaps: [],
    restoreCommand:
      "docker compose -f deploy/compose.yml run --rm deskdb restore --to '<time>' --kit /path/kit.txt",
    archiveTimeoutSeconds: 60,
    ...over,
  }
}

function show(s: PitrStatus, lang: 'en' | 'de' = 'en') {
  vi.mocked(usePitrStatus).mockReturnValue({ isPending: false, error: null, data: s } as never)
  localStorage.setItem('deskdb_locale', lang)
  return render(
    <I18nProvider>
      <PitrPanel />
    </I18nProvider>,
  )
}

describe('PitrPanel', () => {
  beforeEach(() => {
    vi.mocked(usePitrStatus).mockReset()
    localStorage.clear()
  })

  it('shows the window, the lag, the base backups and the restore command', () => {
    show(status())
    expect(screen.getByText('Point-in-time recovery')).toBeTruthy()
    expect(screen.getByText('Restorable')).toBeTruthy()
    expect(screen.getByText('Weekly')).toBeTruthy()
    expect(screen.getByText('Verified')).toBeTruthy()
    expect(screen.getByText(/restore --to '<time>'/)).toBeTruthy()
  })

  it('says when a target holds no base backup of its own yet', () => {
    show(
      status({
        targets: [{ key: 'n', label: 'nas', kind: 'sftp', offsite: true, current: false }],
        baseBackups: [
          {
            id: 'b2',
            label: 'deskdb-b2',
            trigger: 'new_target',
            status: 'running',
            verify: 'pending',
            startedAt: '2026-03-04T09:00:00Z',
          },
        ],
      }),
    )
    expect(screen.getByText(/^nas/)).toBeTruthy()
    expect(screen.getByText(/no base backup here yet/)).toBeTruthy()
    expect(screen.getByText('New target')).toBeTruthy()
  })

  it('puts the chosen moment into the command, in UTC', () => {
    const { container } = show(status())
    const input = container.querySelector('input[type="datetime-local"]') as HTMLInputElement
    fireEvent.change(input, { target: { value: '2026-03-04T10:00:00' } })
    const want = new Date('2026-03-04T10:00:00')
      .toISOString()
      .replace('T', ' ')
      .replace(/\.\d+Z$/, '')
    expect(screen.getByText(new RegExp(`restore --to '${want}'`))).toBeTruthy()
  })

  it('warns about an open gap, local-only mode and a missing replication role', () => {
    show(
      status({
        localOnly: true,
        replication: false,
        openGap: {
          id: 'g',
          timeline: 1,
          firstDropped: 'a',
          lastDropped: 'b',
          droppedCount: 2,
          reason: 'paused',
          unrecoverableFrom: '2026-03-03T10:00:00Z',
          createdAt: '2026-03-03T10:00:00Z',
        },
      }),
    )
    expect(screen.getByText(/Archiving was paused/)).toBeTruthy()
    expect(screen.getByText(/not against losing its disk/)).toBeTruthy()
    expect(screen.getByText(/No replication connection/)).toBeTruthy()
  })

  it('says so when PostgreSQL does not archive, or archives without DeskDB', () => {
    show(status({ mode: 'off' }))
    expect(screen.getByText(/does not archive its WAL/)).toBeTruthy()
  })

  it('speaks German', async () => {
    await loadMessages('de')
    show(status({ mode: 'external' }), 'de')
    expect(screen.getByText(/außerhalb von DeskDB \(archive_mode on, 12 Dateien/)).toBeTruthy()
  })
})

describe('restoreCommandFor', () => {
  it('replaces the placeholder only when a moment is chosen', () => {
    expect(restoreCommandFor("x --to '<time>'", '')).toBe("x --to '<time>'")
    expect(restoreCommandFor("x --to '<time>'", '2026-03-04 09:00:00')).toBe(
      "x --to '2026-03-04 09:00:00'",
    )
  })
})
