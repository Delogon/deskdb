import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import * as queries from './lib/api/queries'
import { I18nProvider } from './lib/i18n'
import { createAppRouter } from './router'

// The pages are stubs that say which part of the address they were given, so
// the test can tell a deep link to the second table from one to the first.
vi.mock('./pages/BaseOverviewPage', () => ({
  BaseOverviewPage: ({ baseId }: { baseId: string }) => <p>overview {baseId}</p>,
}))
vi.mock('./pages/BasePage', () => ({
  BasePage: ({
    baseId,
    tableId,
    viewId,
  }: {
    baseId: string
    tableId?: string
    viewId?: string
  }) => (
    <p>
      table {baseId} {tableId ?? '-'} {viewId ?? '-'}
    </p>
  ),
}))
vi.mock('./pages/WorkspacePage', () => ({ WorkspacePage: () => <p>workspace</p> }))
vi.mock('./pages/SetupPage', () => ({ SetupPage: () => <p>setup</p> }))
vi.mock('./pages/EnrolmentPage', () => ({ EnrolmentPage: () => <p>enrolment page</p> }))
vi.mock('./pages/OAuthConsentPage', () => ({
  OAuthConsentPage: ({ requestId }: { requestId: string }) => <p>consent {requestId || '-'}</p>,
}))
vi.mock('./pages/SignInPage', () => ({ SignInPage: () => <p>sign in</p> }))
vi.mock('./lib/realtime-context', () => ({
  RealtimeProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  useBaseRealtime: () => {},
  useTableRealtime: () => [],
  useWorkspaceRealtime: () => {},
  useRealtimeState: () => 'idle',
}))
vi.mock('./lib/api/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./lib/api/queries')>()
  return {
    ...actual,
    useSetupStatus: vi.fn(),
    useSession: vi.fn(),
  }
})

const mocked = vi.mocked(queries)

async function renderAt(path: string) {
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }))
  render(
    <I18nProvider>
      <RouterProvider router={router} />
    </I18nProvider>,
  )
  // The router paints its first match asynchronously, through the lazy pages.
  await waitForPaint()
  return router
}

async function waitForPaint() {
  await waitFor(() => expect(document.querySelector('p')).not.toBeNull())
}

describe('router', () => {
  beforeAll(() => {
    // The router restores scroll positions, which jsdom does not implement.
    window.scrollTo = () => {}
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mocked.useSetupStatus.mockReturnValue({
      isPending: false,
      data: { needsSetup: false },
    } as unknown as ReturnType<typeof queries.useSetupStatus>)
    mocked.useSession.mockReturnValue({
      session: {
        user: { id: 'u1', name: 'Ada', email: 'ada@example.org' },
        workspaces: [{ id: 'ws-1', name: 'Home', role: 'owner' }],
        security: { enrolmentRequired: false },
      },
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
  })

  it('shows an instance admin without a second factor only the enrolment page', async () => {
    mocked.useSession.mockReturnValue({
      session: {
        user: { id: 'u1', name: 'Ada', email: 'ada@example.org', isAdmin: true },
        workspaces: [{ id: 'ws-1', name: 'Home', role: 'owner' }],
        security: { enrolmentRequired: true },
      },
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    await renderAt('/bases/base-1')

    expect(await screen.findByText('enrolment page')).toBeTruthy()
    expect(screen.queryByText('overview base-1')).toBeNull()
  })

  it('shows a styled not-found page with a link home for an unknown address', async () => {
    await renderAt('/does-not-exist')
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Go to the start page' }).getAttribute('href')).toBe(
      '/',
    )
  })

  it('opens the overview at the address of a base', async () => {
    const router = await renderAt('/bases/base-1')

    expect(await screen.findByText('overview base-1')).toBeTruthy()
    expect(router.state.location.pathname).toBe('/bases/base-1')
  })

  it('opens a deep link to a table, and to a view, naming exactly what it asked for', async () => {
    await renderAt('/bases/base-1/tables/table-2')
    expect(await screen.findByText('table base-1 table-2 -')).toBeTruthy()
  })

  it('opens a deep link to a view of a table that is not the first', async () => {
    await renderAt('/bases/base-1/tables/table-2/views/view-3?record=r1')
    expect(await screen.findByText('table base-1 table-2 view-3')).toBeTruthy()
  })

  it('keeps the address of a table that is not the first when it is typed rather than linked', async () => {
    await renderAt('/bases/base-1/tables/table-9/views/view-7')
    expect(await screen.findByText('table base-1 table-9 view-7')).toBeTruthy()
  })

  it('goes from a table to its overview and into another table by the address alone', async () => {
    const router = await renderAt('/bases/base-1/tables/table-2/views/view-3')
    expect(await screen.findByText('table base-1 table-2 view-3')).toBeTruthy()

    await router.navigate({ to: '/bases/$baseId', params: { baseId: 'base-1' } })
    expect(await screen.findByText('overview base-1')).toBeTruthy()

    await router.navigate({
      to: '/bases/$baseId/tables/$tableId',
      params: { baseId: 'base-1', tableId: 'table-1' },
    })
    expect(await screen.findByText('table base-1 table-1 -')).toBeTruthy()
    expect(router.state.location.pathname).toBe('/bases/base-1/tables/table-1')
  })

  it('sends a signed-out person to sign in and back to the same consent request', async () => {
    sessionStorage.clear()
    mocked.useSession.mockReturnValue({
      session: null,
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    const router = await renderAt('/oauth/consent?request=req_1')
    await waitFor(() => expect(router.state.location.pathname).toBe('/sign-in'))
    expect(sessionStorage.getItem('deskdb_oauth_request')).toBe('req_1')
  })

  it('returns to the consent request after sign-in, once', async () => {
    sessionStorage.setItem('deskdb_oauth_request', 'req_1')
    const router = await renderAt('/')
    expect(await screen.findByText('consent req_1')).toBeTruthy()
    expect(router.state.location.pathname).toBe('/oauth/consent')
    expect(router.state.location.searchStr).toContain('request=req_1')
  })

  it('does not remember an id that is not safe in an address', async () => {
    sessionStorage.clear()
    mocked.useSession.mockReturnValue({
      session: null,
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    const router = await renderAt('/oauth/consent?request=a%2F..%2Fb')
    await waitFor(() => expect(router.state.location.pathname).toBe('/sign-in'))
    expect(sessionStorage.getItem('deskdb_oauth_request')).toBeNull()
  })
})
