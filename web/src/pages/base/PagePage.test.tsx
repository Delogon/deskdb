// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import axe from 'axe-core'
import type { ReactNode } from 'react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../lib/api/errors'
import * as pages from '../../lib/api/pages'
import { I18nProvider } from '../../lib/i18n'
import { createAppRouter } from '../../router'

vi.mock('../../components/AppShell', () => ({
  AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main>,
}))
vi.mock('./TableTabBar', () => ({ TableTabBar: () => <nav aria-label="Tables">tabs</nav> }))
vi.mock('../../lib/realtime-context', () => ({
  RealtimeProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  useBaseRealtime: () => {},
  useWorkspaceRealtime: () => {},
  useRealtimeClient: () => null,
}))
vi.mock('../../lib/api/queries', async (importOriginal) => {
  const query = (data: unknown) => () => ({ data, isLoading: false })
  return {
    ...(await importOriginal<typeof import('../../lib/api/queries')>()),
    useSetupStatus: query({ needsSetup: false }),
    useSession: () => ({
      loading: false,
      session: {
        user: { id: 'u1', email: 'a@example.org' },
        security: {},
        workspaces: [{ id: 'w1', timeZone: 'UTC', role: 'editor', capabilities: [] }],
      },
    }),
    useBase: query({ id: 'b1', name: 'Base', workspaceId: 'w1' }),
    useBases: query([]),
    useTables: query([]),
    useCreateTable: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useManageTables: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useBaseOverview: query({
      tables: [{ id: 't1', name: 'Tasks', views: [{ id: 'v1', name: 'Board' }] }],
    }),
  }
})
vi.mock('../../lib/api/pages', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../lib/api/pages')>()),
  getPage: vi.fn(),
  postPageData: vi.fn(),
}))

const api = vi.mocked(pages)

const block = (
  id: string,
  type: string,
  at: [number, number, number, number],
  props: Record<string, unknown> = {},
): pages.PageBlock => ({ id, type, x: at[0], y: at[1], w: at[2], h: at[3], props })

function page(blocks: pages.PageBlock[], more: Partial<pages.Page> = {}): pages.Page {
  return {
    id: 'p1',
    baseId: 'b1',
    name: 'My page',
    icon: '',
    position: 0,
    access: 'base',
    version: 1,
    document: { version: 1, variables: [{ name: 'status', type: 'select' }], blocks },
    canEdit: false,
    createdAt: '',
    updatedAt: '',
    ...more,
  }
}

const sample = [
  block('b3', 'text', [6, 1, 6, 2], { markdown: 'Right *side*' }),
  block('b1', 'heading', [0, 0, 12, 1], { text: 'Overview', level: 1 }),
  block('b2', 'text', [0, 1, 6, 2], { markdown: 'Left side' }),
  block('b4', 'divider', [0, 3, 12, 1]),
  block('b5', 'links', [0, 4, 12, 1], {
    style: 'buttons',
    items: [
      { tableId: 't1' },
      { viewId: 'v1' },
      { tableId: 'hidden', label: 'Secret payroll' },
      { url: 'https://example.org', label: 'Help' },
    ],
  }),
]

async function open(path = '/bases/b1/pages/p1') {
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <RouterProvider router={router} />
      </I18nProvider>
    </QueryClientProvider>,
  )
  await screen.findByRole('navigation', { name: 'Tables' })
  return router
}

beforeAll(() => {
  window.scrollTo = () => {}
})

beforeEach(() => {
  localStorage.setItem('deskdb_locale', 'en')
  vi.clearAllMocks()
  api.postPageData.mockResolvedValue({ blocks: {} })
})

describe('a page', () => {
  it('lays blocks out on the grid and reads them in order', async () => {
    api.getPage.mockResolvedValue(page(sample))
    await open()
    await screen.findByText('Left side')
    await screen.findByRole('link', { name: 'Tasks' })
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('My page')
    expect(screen.getByRole('heading', { level: 2 }).textContent).toBe('Overview')
    const hosts = [...document.querySelectorAll<HTMLElement>('[data-block]')]
    expect(hosts.map((host) => host.dataset.block)).toEqual(['b1', 'b2', 'b3', 'b4', 'b5'])
    expect(hosts[2]?.style.getPropertyValue('--column')).toBe('7 / span 6')
    expect(hosts[2]?.style.getPropertyValue('--row')).toBe('2 / span 2')
    // Stacked below 768 px: the grid is only there from that width on.
    const grid = hosts[0]?.parentElement?.className
    expect(grid).toContain('flex-col')
    expect(grid).toContain('md:grid-cols-12')
    expect(screen.getAllByRole('region').map((r) => r.getAttribute('aria-label'))).toEqual([
      'Overview',
      'Text',
      'Text 2',
      'Links',
    ])
  })

  it('leaves out a link to what the viewer may not see, label and all', async () => {
    api.getPage.mockResolvedValue(page(sample))
    await open()
    expect((await screen.findByRole('link', { name: 'Board' })).getAttribute('href')).toBe(
      '/bases/b1/tables/t1/views/v1',
    )
    expect(screen.getByRole('link', { name: 'Help' })).toBeTruthy()
    expect(screen.queryByText('Secret payroll')).toBeNull()
  })

  it('has no accessibility violations', async () => {
    api.getPage.mockResolvedValue(page(sample))
    await open()
    await screen.findByRole('link', { name: 'Tasks' })
    await screen.findByText('Left side')
    const result = await axe.run(document.body, {
      // jsdom paints nothing.
      rules: { 'color-contrast': { enabled: false } },
    })
    expect(result.violations.map((v) => `${v.id}: ${v.nodes[0]?.html}`)).toEqual([])
  })

  it('keeps the rest of the page when a block breaks', async () => {
    const quiet = vi.spyOn(console, 'error').mockImplementation(() => {})
    api.getPage.mockResolvedValue(
      page([
        block('b1', 'text', [0, 0, 12, 1], { markdown: 5 }),
        block('b2', 'text', [0, 1, 12, 1], { markdown: 'Still here' }),
        block('b3', 'nonsense', [0, 2, 12, 1]),
      ]),
    )
    await open()
    await screen.findByText('Still here')
    await screen.findByText('This block could not be shown.')
    screen.getByText('This kind of block is not available in this version.')
    quiet.mockRestore()
  })

  it('says of a block the viewer may not see only that', async () => {
    api.getPage.mockResolvedValue(page([block('b1', 'list', [0, 0, 12, 4], { tableId: 't9' })]))
    api.postPageData.mockResolvedValue({ blocks: { b1: { ok: false, code: 'not_available' } } })
    await open()
    await screen.findByText('Not available to you')
  })

  it('tells only editors what no longer fits', async () => {
    const problems = [{ blockId: 'b1', code: 'unknown_field', message: 'Block b1: gone.' }]
    api.getPage.mockResolvedValue(page(sample, { canEdit: true, problems }))
    await open()
    expect((await screen.findByRole('note')).textContent).toContain('Block b1: gone.')
  })

  it('sends the variables of the address, and follows its changes', async () => {
    api.getPage.mockResolvedValue(page(sample))
    const router = await open('/bases/b1/pages/p1?v.status=open')
    await waitFor(() =>
      expect(api.postPageData).toHaveBeenLastCalledWith('p1', { variables: { status: 'open' } }),
    )
    router.history.push('/bases/b1/pages/p1')
    await waitFor(() =>
      expect(api.postPageData).toHaveBeenLastCalledWith('p1', { variables: { status: null } }),
    )
  })

  it('shows nothing of a page that is missing or of another base', async () => {
    api.getPage.mockRejectedValue(new ApiError(404, 'no'))
    await open()
    await screen.findByText('This page does not exist or is not available to you.')
  })

  it('does not show a page under another base', async () => {
    api.getPage.mockResolvedValue(page(sample, { baseId: 'b2' }))
    await open()
    await screen.findByText('This page does not exist or is not available to you.')
    expect(screen.queryByText('My page')).toBeNull()
  })

  it('tries again after a failure', async () => {
    api.getPage.mockRejectedValueOnce(new ApiError(500, 'Broken.'))
    api.getPage.mockRejectedValueOnce(new ApiError(500, 'Broken.'))
    api.getPage.mockRejectedValueOnce(new ApiError(500, 'Broken.'))
    api.getPage.mockResolvedValue(page(sample))
    const client = new QueryClient({ defaultOptions: { queries: { retryDelay: 0 } } })
    const router = createAppRouter(createMemoryHistory({ initialEntries: ['/bases/b1/pages/p1'] }))
    render(
      <QueryClientProvider client={client}>
        <I18nProvider>
          <RouterProvider router={router} />
        </I18nProvider>
      </QueryClientProvider>,
    )
    const alert = await screen.findByRole('alert')
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    await screen.findByText('Left side')
  })
})
