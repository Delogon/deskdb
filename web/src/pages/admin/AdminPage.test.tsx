import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useSession } from '../../lib/api/queries'
import { I18nProvider, useI18n } from '../../lib/i18n'
import { AdminPage } from './AdminPage'
import { adminSections } from './registry'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { section: string } }) => (
    <a href={`/admin/${params?.section}`} {...(rest as object)}>
      {children}
    </a>
  ),
  useNavigate: () => vi.fn(),
}))
vi.mock('../../components/AppShell', () => ({
  AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}))
vi.mock('../../lib/api/queries', () => ({ useSession: vi.fn() }))
// The sections load their data on their own; they are not under test here.
vi.mock('./sections/ScorecardSection', async (original) => {
  const real = await original<typeof import('./sections/ScorecardSection')>()
  return { section: { ...real.section, Component: () => <p>scorecard body</p> } }
})
vi.mock('./sections/UsersSection', async (original) => {
  const real = await original<typeof import('./sections/UsersSection')>()
  return { section: { ...real.section, Component: () => <p>users body</p> } }
})
vi.mock('./sections/WorkspacesSection', async (original) => {
  const real = await original<typeof import('./sections/WorkspacesSection')>()
  return { section: { ...real.section, Component: () => <p>workspaces body</p> } }
})

function Labels() {
  const { t } = useI18n()
  return <>{adminSections.map((s) => `${s.id}=${t[s.label]}`).join(';')}</>
}

function asAdmin(isAdmin: boolean) {
  vi.mocked(useSession).mockReturnValue({
    session: { user: { id: 'u', email: 'a@b.c', name: 'A', isAdmin }, workspaces: [] },
    loading: false,
  } as never)
}

function renderPage(sectionId?: string) {
  render(
    <I18nProvider>
      <AdminPage sectionId={sectionId} />
    </I18nProvider>,
  )
}

describe('AdminPage', () => {
  beforeEach(() => localStorage.setItem('deskdb_locale', 'en'))

  it('registers the scorecard first, then users, workspaces, registration and quotas', () => {
    expect(adminSections.map((s) => s.id)).toEqual([
      'scorecard',
      'alerts',
      'users',
      'workspaces',
      'registration',
      'quotas',
      'security',
      'agents',
      'backups',
      'jobs',
      'email',
      'ai',
      'storage',
      'app-databases',
      'table-health',
      'disk',
      'encryption',
      'extensions',
      'system',
    ])
  })

  it('has a unique address and an i18n label for every section', () => {
    render(
      <I18nProvider>
        <Labels />
      </I18nProvider>,
    )
    expect(new Set(adminSections.map((s) => s.id)).size).toBe(adminSections.length)
    expect(
      screen.getByText(
        /scorecard=Setup scorecard;alerts=Alerts;users=Users;workspaces=Workspaces;registration=Registration;quotas=Quotas/,
      ),
    ).toBeTruthy()
  })

  it('opens the scorecard by default, with a sidebar of all sections', () => {
    asAdmin(true)
    renderPage()
    expect(screen.getByText('scorecard body')).toBeTruthy()
    const nav = screen.getByRole('navigation', { name: 'Administration sections' })
    expect(nav.querySelectorAll('a').length).toBe(adminSections.length)
    expect(nav.querySelector('[aria-current="page"]')?.textContent).toBe('Setup scorecard')
  })

  it('groups the sidebar under headings', () => {
    asAdmin(true)
    renderPage()
    const nav = screen.getByRole('navigation', { name: 'Administration sections' })
    const groups = Array.from(nav.querySelectorAll('fieldset'))
    expect(groups.map((g) => g.querySelector('legend')?.textContent)).toEqual([
      'Overview',
      'People',
      'Data safety',
      'AI',
      'System',
    ])
    expect(groups[3]?.querySelectorAll('a').length).toBe(2)
    expect(nav.querySelectorAll('a').length).toBe(adminSections.length)
  })

  it('opens the section the address names', () => {
    asAdmin(true)
    renderPage('workspaces')
    expect(screen.getByText('workspaces body')).toBeTruthy()
    expect(screen.queryByText('scorecard body')).toBeNull()
  })

  it('shows nothing of the panel to anybody who is not an admin', () => {
    asAdmin(false)
    renderPage()
    expect(screen.getByText('Page not found.')).toBeTruthy()
    expect(screen.queryByRole('navigation', { name: 'Administration sections' })).toBeNull()
  })
})
