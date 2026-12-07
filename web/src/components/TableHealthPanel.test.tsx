import { fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type BaseHealth,
  type FindingView,
  type TableHealth,
  useBaseHealth,
  useHealthActions,
} from '../lib/api/tableHealth'
import { I18nProvider } from '../lib/i18n'
import { loadMessages } from '../locales'
import { TableHealthPanel } from './TableHealthPanel'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { tableId: string } }) => (
    <a href={`/t/${params?.tableId}`} {...(rest as object)}>
      {children}
    </a>
  ),
}))
vi.mock('../lib/api/tableHealth', () => ({ useBaseHealth: vi.fn(), useHealthActions: vi.fn() }))
// M7-D08: the history setting of a table has its own test.
vi.mock('./HistoryKeep', () => ({ HistoryKeep: () => null }))
vi.mock('./AutoIndexSwitch', () => ({ AutoIndexSwitch: () => null }))

const apply = vi.fn()
const dismiss = vi.fn()
const cancel = vi.fn()

function table(extra: Partial<TableHealth> = {}): TableHealth {
  return {
    tableId: 't1',
    baseId: 'b1',
    name: 'Orders',
    rows: 5_200_000,
    bytes: 900 * 1024 ** 2,
    indexBytes: 300 * 1024 ** 2,
    toastBytes: 0,
    totalBytes: 1200 * 1024 ** 2,
    deadRatio: 0.4,
    growthPerDay: 12_000,
    bytesGrowthPerDay: 40 * 1024 ** 2,
    inserts: 100,
    updates: 20,
    deletes: 3,
    sizeClass: 'large',
    sampledSince: '2026-11-01T03:10:00Z',
    findings: [
      {
        kind: 'table.bloat',
        severity: 'attention',
        fields: [],
        dismissed: false,
        evidence: {
          deadRows: 2_000_000,
          liveRows: 3_200_000,
          deadRatio: 0.4,
          lastAutovacuum: null,
        },
      },
      {
        kind: 'table.large',
        severity: 'info',
        fields: [],
        dismissed: false,
        evidence: { rows: 5_200_000, largeRows: 1_000_000, modes: ['capped_counts'] },
      },
      {
        kind: 'other.thing',
        severity: 'advice',
        fields: [{ id: 'f1', name: 'Due date' }],
        dismissed: false,
        action: { kind: 'build', auto: false },
        evidence: { view: 'Overdue' },
      },
    ],
    jobs: [
      {
        id: 'j1',
        kind: 'index.build',
        state: 'running',
        done: 40,
        total: 100,
        phase: 'building',
        needBytes: 0,
        cancelRequested: false,
        createdAt: '2026-12-06T10:00:00Z',
        updatedAt: '2026-12-06T10:00:00Z',
      },
    ],
    ...extra,
  }
}

function setup(data: BaseHealth, canChange = true, locale = 'en') {
  localStorage.setItem('deskdb_locale', locale)
  vi.mocked(useBaseHealth).mockReturnValue({ data, isPending: false } as never)
  vi.mocked(useHealthActions).mockReturnValue({
    apply: { mutate: apply, isPending: false },
    dismiss: { mutate: dismiss, isPending: false },
    cancel: { mutate: cancel, isPending: false },
  } as never)
  return render(
    <I18nProvider>
      <TableHealthPanel baseId="b1" canChange={canChange} />
    </I18nProvider>,
  )
}

describe('TableHealthPanel', () => {
  beforeEach(() => {
    apply.mockReset()
    dismiss.mockReset()
    cancel.mockReset()
  })

  it('shows the numbers of a table and its size class', () => {
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 })
    const row = screen.getByRole('row', { name: /Orders/ })
    expect(within(row).getByText('about 5,200,000')).toBeTruthy()
    expect(within(row).getByText('1.2 GB')).toBeTruthy()
    expect(within(row).getByText('Large')).toBeTruthy()
    expect(within(row).getByText(/12,000 records a day, 40 MB a day/)).toBeTruthy()
  })

  it('says each finding in plain words with its evidence', () => {
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 })
    expect(screen.getByText(/Many dead rows/)).toBeTruthy()
    expect(
      screen.getByText(/About 40 % of the stored rows \(2,000,000 of 5,200,000\)/),
    ).toBeTruthy()
    expect(screen.getByText(/Automatic cleanup has not run on it yet/)).toBeTruthy()
    expect(screen.getByText('Record counts are capped.')).toBeTruthy()
    expect(screen.getByText('About: Due date')).toBeTruthy()
    // A kind this screen has no words for still shows its evidence.
    expect(screen.getByText('Finding other.thing')).toBeTruthy()
    expect(screen.getByText('view: Overdue')).toBeTruthy()
  })

  it('applies and dismisses with the schema right, naming the finding and the table', () => {
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 })
    fireEvent.click(screen.getByRole('button', { name: /Apply .*Finding other.thing.* on Orders/ }))
    expect(apply).toHaveBeenCalledWith({ tableId: 't1', kind: 'other.thing', fieldIds: ['f1'] })
    fireEvent.click(screen.getByRole('button', { name: /Dismiss .*Many dead rows.* for Orders/ }))
    expect(dismiss).toHaveBeenCalledWith({ tableId: 't1', kind: 'table.bloat' })
  })

  it('offers no buttons without the schema right', () => {
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 }, false)
    expect(screen.queryByRole('button', { name: /Dismiss/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /Apply/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /Cancel the/ })).toBeNull()
    expect(screen.getByText(/Many dead rows/)).toBeTruthy()
  })

  it('shows a running job with its progress and cancels it', () => {
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 })
    expect(screen.getByText('building: 40 of 100')).toBeTruthy()
    const bar = screen.getByRole('progressbar', { name: 'Index build' })
    expect(bar.getAttribute('value')).toBe('40')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel the Index build job' }))
    expect(cancel).toHaveBeenCalledWith('j1')
  })

  it('hides dismissed findings until asked', () => {
    const t = table()
    const [first, ...rest] = t.findings
    t.findings = [{ ...first, dismissed: true } as FindingView, ...rest]
    setup({ tables: [t], jobs: [], largeRows: 1_000_000 })
    expect(screen.queryByText(/Many dead rows/)).toBeNull()
    fireEvent.click(screen.getByLabelText('Show dismissed findings'))
    expect(screen.getByText(/Many dead rows/)).toBeTruthy()
    expect(screen.getByText(/Dismissed\. It comes back/)).toBeTruthy()
  })

  it('is written in German too', async () => {
    await loadMessages('de')
    setup({ tables: [table()], jobs: [], largeRows: 1_000_000 }, true, 'de')
    expect(screen.getByRole('heading', { name: 'Tabellengesundheit' })).toBeTruthy()
    expect(screen.getByText(/Viele tote Zeilen/)).toBeTruthy()
    expect(screen.getByText('Groß')).toBeTruthy()
  })

  it('says so when a base has no tables', () => {
    setup({ tables: [], jobs: [], largeRows: 1_000_000 })
    expect(screen.getByText('This base has no tables yet.')).toBeTruthy()
  })
})
