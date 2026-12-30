import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type AdminOverview,
  useAdminTableHealth,
  useCancelAdminJob,
} from '../../../lib/api/tableHealth'
import { I18nProvider } from '../../../lib/i18n'
import { TableHealthSection } from './TableHealthSection'

vi.mock('../../../lib/api/tableHealth', () => ({
  useAdminTableHealth: vi.fn(),
  useCancelAdminJob: vi.fn(),
}))

const cancel = vi.fn()

const row = (name: string, base: string, bytes: number, extra = {}) => ({
  tableId: `id-${name}`,
  baseId: 'b',
  name,
  baseName: base,
  workspaceId: 'w',
  rows: 1000,
  bytes,
  indexBytes: 0,
  toastBytes: 0,
  totalBytes: bytes,
  deadRatio: 0,
  growthPerDay: 0,
  bytesGrowthPerDay: 0,
  inserts: 0,
  updates: 0,
  deletes: 0,
  sizeClass: 'small' as const,
  findings: [],
  jobs: [],
  ...extra,
})

function overview(): AdminOverview {
  return {
    tables: 2,
    totalBytes: 3 * 1024 ** 3,
    largeRows: 1_000_000,
    appDatabases: [
      {
        name: 'shop',
        database: 'app_shop',
        sizeBytes: 5 * 1024 ** 2,
        sizeLimitBytes: 0,
        bytesGrowthPerDay: -1024,
      },
    ],
    largest: [row('Events', 'Telemetry', 2 * 1024 ** 3), row('Orders', 'Shop', 1024 ** 3)],
    attention: [
      row('Events', 'Telemetry', 2 * 1024 ** 3, {
        findings: [
          {
            kind: 'disk.growth',
            severity: 'attention',
            fields: [],
            dismissed: false,
            evidence: {
              bytesPerDay: 100 * 1024 ** 2,
              roomBytes: 1024 ** 3,
              days: 10,
              basedOnDays: 20,
            },
          },
        ],
      }),
    ],
    jobs: [
      {
        id: 'j1',
        kind: 'table.convert',
        state: 'running',
        done: 5,
        total: 10,
        phase: 'copying',
        needBytes: 0,
        cancelRequested: false,
        createdAt: '2026-12-06T10:00:00Z',
        updatedAt: '2026-12-06T10:00:00Z',
      },
    ],
  }
}

function setup(data: AdminOverview) {
  localStorage.setItem('deskdb_locale', 'en')
  vi.mocked(useAdminTableHealth).mockReturnValue({ data, isPending: false } as never)
  vi.mocked(useCancelAdminJob).mockReturnValue({ mutate: cancel, isPending: false } as never)
  return render(
    <I18nProvider>
      <TableHealthSection />
    </I18nProvider>,
  )
}

describe('TableHealthSection', () => {
  beforeEach(() => cancel.mockReset())

  it('lists the largest tables with their base and size', () => {
    setup(overview())
    expect(
      screen.getByText('2 tables take 3 GB in total. A table is large from 1,000,000 records.'),
    ).toBeTruthy()
    expect(screen.getByText('Telemetry')).toBeTruthy()
    expect(screen.getByText('2 GB')).toBeTruthy()
  })

  it('shows what needs attention with the evidence in words', () => {
    setup(overview())
    expect(screen.getByText('Disk filling up')).toBeTruthy()
    expect(
      screen.getByText(/At 100 MB a day, this table alone would use up the 1 GB left/),
    ).toBeTruthy()
  })

  it('shows running jobs and cancels one', () => {
    setup(overview())
    expect(screen.getByText('copying: 5 of 10')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel the Table conversion job' }))
    expect(cancel).toHaveBeenCalledWith('j1')
  })

  it('lists the app databases with size, limit and growth', () => {
    setup(overview())
    const row = screen.getByRole('row', { name: /app_shop/ })
    expect(row.textContent).toMatch(/5 MB.*None.*−1 KB/)
  })

  it('says when nothing needs attention', () => {
    setup({ ...overview(), attention: [], jobs: [] })
    expect(screen.getByText('No table needs attention.')).toBeTruthy()
    expect(screen.getByText('No heavy job is running or waiting.')).toBeTruthy()
  })
})
