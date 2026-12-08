import { fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type ScorecardReport,
  type ScorecardRow,
  useAdminScorecard,
  useStartCollationReindex,
  useUpdateScorecardSettings,
} from '../../../lib/api/adminScorecard'
import { I18nProvider } from '../../../lib/i18n'
import { loadMessages } from '../../../locales'
import { ScorecardSection } from './ScorecardSection'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { section: string } }) => (
    <a href={`/admin/${params?.section}`} {...(rest as object)}>
      {children}
    </a>
  ),
}))
vi.mock('../../../lib/api/adminScorecard', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminScorecard')>()),
  useAdminScorecard: vi.fn(),
  useUpdateScorecardSettings: vi.fn(),
  useStartCollationReindex: vi.fn(),
}))

vi.mock('../../../lib/api/adminKit', () => ({
  useShowRecoveryKit: () => ({ mutate: vi.fn(), data: undefined, error: null }),
  useConfirmRecoveryKit: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
}))

const mutate = vi.fn()
const reindexMutate = vi.fn()

function row(extra: Partial<ScorecardRow>): ScorecardRow {
  return {
    id: 'backups',
    title: 'Backups are scheduled and recent',
    why: 'why',
    status: 'pass',
    code: 'ok',
    detail: 'The last backup was today.',
    fix: { section: 'backups' },
    ...extra,
  }
}

function setup(checks: ScorecardRow[], extra: Partial<ScorecardReport> = {}) {
  const report: ScorecardReport = {
    checks,
    evaluatedAt: '2026-12-04T10:00:00Z',
    updateCheck: false,
    summary: { pass: 1, warning: 1, failing: 1, skipped: 1 },
    ...extra,
  }
  vi.mocked(useAdminScorecard).mockReturnValue({
    data: report,
    isPending: false,
    error: null,
    refetch: vi.fn(),
  } as never)
  vi.mocked(useUpdateScorecardSettings).mockReturnValue({
    mutate,
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useStartCollationReindex).mockReturnValue({
    mutate: reindexMutate,
    isPending: false,
    isSuccess: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <ScorecardSection />
    </I18nProvider>,
  )
}

describe('ScorecardSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('shows one row per check with its status, why it matters and where to fix it', () => {
    setup([
      row({ id: 'backups', status: 'failing', code: 'none', detail: 'No backup schedule is set.' }),
      row({
        id: 'public_origin',
        status: 'warning',
        detail: 'Plain HTTP on this machine.',
        fix: { setting: 'DESKDB_PUBLIC_ORIGIN' },
      }),
      row({ id: 'disk', status: 'pass', detail: 'data 60% free.', fix: { section: 'storage' } }),
      row({ id: 'updates', status: 'skipped', detail: 'Not enabled.', fix: { setting: 'x' } }),
    ])
    expect(screen.getByRole('status').textContent).toBe(
      '1 passed, 1 warnings, 1 failing, 1 skipped',
    )
    // Passed and skipped checks sit behind a disclosure.
    expect(screen.getAllByRole('listitem').map((i) => i.getAttribute('data-status'))).toEqual([
      'failing',
      'warning',
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Passed or skipped (2)' }))
    const items = screen.getAllByRole('listitem')
    expect(items.map((i) => i.getAttribute('data-status'))).toEqual([
      'failing',
      'warning',
      'pass',
      'skipped',
    ])
    const failing = within(items[0] as HTMLElement)
    expect(failing.getByText('Failing')).toBeTruthy() // the status is text, not only colour
    expect(failing.getByText('No backup schedule is set.')).toBeTruthy()
    expect(failing.getByText(/Why it matters/)).toBeTruthy()
    expect(failing.getByRole('link', { name: 'Open Backups' }).getAttribute('href')).toBe(
      '/admin/backups',
    )
    // The exact setting to change.
    expect(within(items[1] as HTMLElement).getByText('DESKDB_PUBLIC_ORIGIN')).toBeTruthy()
    // A passing check offers no fix.
    expect(within(items[2] as HTMLElement).queryByRole('link')).toBeNull()
  })

  it('lists failing before warning whatever order the server sent', () => {
    setup([
      row({ id: 'public_origin', status: 'warning', detail: 'w' }),
      row({ id: 'backups', status: 'failing', detail: 'f' }),
    ])
    expect(screen.getAllByRole('listitem').map((i) => i.getAttribute('data-status'))).toEqual([
      'failing',
      'warning',
    ])
  })

  it('opens the recovery kit step from the failing row', () => {
    setup([
      row({
        id: 'secret_key',
        status: 'failing',
        code: 'unconfirmed',
        fix: { action: 'download_recovery_kit' },
      }),
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Download and confirm the kit' }))
    expect(screen.getByRole('region', { name: 'Recovery kit' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Download and confirm the kit' })).toBeNull()
  })

  it('offers to enable update checks, which are off by default, and to turn them off again', () => {
    setup([
      row({
        id: 'updates',
        status: 'skipped',
        code: 'off',
        fix: { setting: 'scorecard.update_check', action: 'enable_update_check' },
      }),
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Enable update checks' }))
    expect(mutate).toHaveBeenCalledWith({ updateCheck: true })
    expect(screen.queryByRole('button', { name: 'Turn update checks off' })).toBeNull()
  })

  it('offers the index rebuild on a collation warning', () => {
    setup([
      row({
        id: 'db_collation',
        status: 'warning',
        code: 'mismatch',
        fix: { section: 'system', action: 'reindex_collation' },
      }),
    ])
    fireEvent.click(screen.getByRole('button', { name: 'Rebuild the indexes now' }))
    expect(reindexMutate).toHaveBeenCalled()
  })

  it('turns update checks off when they are on', () => {
    setup([row({ id: 'updates', status: 'pass', fix: { action: 'enable_update_check' } })], {
      updateCheck: true,
    })
    fireEvent.click(screen.getByRole('button', { name: 'Turn update checks off' }))
    expect(mutate).toHaveBeenCalledWith({ updateCheck: false })
  })

  it('shows a check a module added with the title the server sent, and German titles in German', async () => {
    localStorage.setItem('deskdb_locale', 'de')
    await loadMessages('de')
    setup([
      row({ id: 'module_x', title: 'Module X is ready', status: 'pass' }),
      row({ id: 'backups', status: 'failing', fix: { section: 'backups' } }),
    ])
    fireEvent.click(screen.getByRole('button', { name: /Bestanden/ }))
    expect(screen.getByText('Module X is ready')).toBeTruthy()
    expect(screen.getByText('Backups sind geplant und aktuell')).toBeTruthy()
    expect(screen.getByText('Fehlgeschlagen')).toBeTruthy()
  })
})
