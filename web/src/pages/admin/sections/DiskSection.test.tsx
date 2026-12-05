import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type DiskStatus, useAdminDisk, useReleaseBallast } from '../../../lib/api/adminDisk'
import { I18nProvider } from '../../../lib/i18n'
import { DiskSection } from './DiskSection'

vi.mock('../../../lib/api/adminDisk', () => ({ useAdminDisk: vi.fn(), useReleaseBallast: vi.fn() }))

const release = vi.fn()

function status(extra: Partial<DiskStatus> = {}): DiskStatus {
  return {
    enabled: true,
    level: 'critical',
    readOnly: true,
    recoveryCommand: 'deskdb ballast release',
    volumes: [
      {
        names: ['data', 'attachments'],
        path: '/var/lib/deskdb',
        freeBytes: 300 * 1024 ** 2,
        totalBytes: 20 * 1024 ** 3,
        warningBytes: 2 * 1024 ** 3,
        criticalBytes: 500 * 1024 ** 2,
        level: 'critical',
      },
    ],
    ballast: {
      enabled: true,
      exists: true,
      bytes: 1024 ** 3,
      wantedBytes: 1024 ** 3,
      path: '/var/lib/deskdb/ballast',
    },
    ...extra,
  }
}

function setup(data: DiskStatus, locale = 'en') {
  localStorage.setItem('deskdb_locale', locale)
  vi.mocked(useAdminDisk).mockReturnValue({ data, isPending: false } as never)
  vi.mocked(useReleaseBallast).mockReturnValue({
    mutate: release,
    isPending: false,
    isSuccess: false,
  } as never)
  return render(
    <I18nProvider>
      <DiskSection />
    </I18nProvider>,
  )
}

describe('DiskSection', () => {
  beforeEach(() => release.mockReset())

  it('shows the volumes, read-only mode and the recovery steps', () => {
    setup(status())
    expect(screen.getByText(/Data, Attachments/)).toBeTruthy()
    expect(screen.getByText('300 MB of 20 GB')).toBeTruthy()
    expect(screen.getByRole('alert').textContent).toContain('read-only')
    expect(screen.getByText(/Find what takes the room/)).toBeTruthy()
    expect(screen.getByText('deskdb ballast release')).toBeTruthy()
  })

  it('releases the ballast only after a confirmation', () => {
    setup(status())
    fireEvent.click(screen.getByRole('button', { name: 'Release the ballast' }))
    expect(release).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Release the ballast' }))
    expect(release).toHaveBeenCalledTimes(1)
  })

  it('offers no release without a ballast, in German too', async () => {
    setup(
      status({ ballast: { enabled: true, exists: false, bytes: 0, wantedBytes: 1, path: '' } }),
      'de',
    )
    expect(await screen.findByText(/keine Ballastdatei/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Ballast freigeben' })).toBeNull()
  })
})
