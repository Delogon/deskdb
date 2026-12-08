import { fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type AlertView, useAcknowledgeAlert, useAdminAlerts } from '../lib/api/adminAlerts'
import { I18nProvider } from '../lib/i18n'
import { AlertBanner, adminSectionOf } from './AlertBanner'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { section: string } }) => (
    <a href={`/admin/${params?.section}`} {...(rest as object)}>
      {children}
    </a>
  ),
}))
vi.mock('../lib/api/adminAlerts', async (original) => ({
  ...(await original<typeof import('../lib/api/adminAlerts')>()),
  useAdminAlerts: vi.fn(),
  useAcknowledgeAlert: vi.fn(),
}))

const acknowledge = vi.fn()

function alert(extra: Partial<AlertView>): AlertView {
  return {
    id: 'a-1',
    key: 'backup.failed',
    severity: 'critical',
    title: 'A backup failed',
    message: 'disk full',
    args: {},
    path: '/admin/backups',
    firstSeenAt: '2026-12-05T03:00:00Z',
    lastSeenAt: '2026-12-05T03:00:00Z',
    ...extra,
  }
}

function setup(open: AlertView[], isAdmin = true) {
  vi.mocked(useAdminAlerts).mockReturnValue({ data: { open, history: [] } } as never)
  vi.mocked(useAcknowledgeAlert).mockReturnValue({ mutate: acknowledge, isPending: false } as never)
  return render(
    <I18nProvider>
      <AlertBanner isAdmin={isAdmin} />
    </I18nProvider>,
  )
}

describe('AlertBanner', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    acknowledge.mockReset()
  })

  it('shows an open alert with a link to the fix', () => {
    setup([alert({})])
    expect(screen.getByRole('alert').textContent).toContain('A backup failed')
    expect(screen.getByRole('link', { name: 'Fix' }).getAttribute('href')).toBe('/admin/backups')
  })

  it('lets the admin acknowledge it', () => {
    setup([alert({})])
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }))
    expect(acknowledge).toHaveBeenCalledWith('a-1')
  })

  it('shows nothing for an alert that is acknowledged, or when there is none', () => {
    const { container } = setup([alert({ acknowledgedAt: '2026-12-05T04:00:00Z' })])
    expect(container.textContent).toBe('')
    setup([])
  })

  it('asks for nothing and shows nothing for anybody who is not an admin', () => {
    const { container } = setup([alert({})], false)
    expect(container.textContent).toBe('')
    expect(vi.mocked(useAdminAlerts)).toHaveBeenCalledWith(false)
  })

  it('knows which paths are admin sections', () => {
    expect(adminSectionOf('/admin/backups')).toBe('backups')
    expect(adminSectionOf('/bases/x')).toBeUndefined()
    expect(adminSectionOf(undefined)).toBeUndefined()
  })

  it('names the first failing setup check and counts the rest', () => {
    setup([
      alert({
        key: 'scorecard.failing',
        severity: 'warning',
        title: 'Setup checks are failing: 2',
        args: { items: '* Data checksums are off: enable them\n* Backups: none' },
        path: '/admin/scorecard',
      }),
    ])
    expect(screen.getByRole('status').textContent).toContain(
      'Setup check failing: Data checksums are off and 1 more',
    )
  })

  it('renders nothing for a non-admin', () => {
    const { container } = setup([alert({})], false)
    expect(container.textContent).toBe('')
  })
})
