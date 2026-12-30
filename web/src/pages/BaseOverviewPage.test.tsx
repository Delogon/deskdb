import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import type { BaseOverview, Table, View } from '../lib/api/generated'
import * as queries from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { cleanupMenus, openMenu } from '../test/menu'
import { BaseOverviewPage } from './BaseOverviewPage'

vi.mock('../components/AppShell', () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}))
vi.mock('../lib/realtime-context', () => ({ useBaseRealtime: () => {} }))
// The table health panel loads its own data and has its own tests.
vi.mock('../components/TableHealthPanel', () => ({ TableHealthPanel: () => null }))
vi.mock('../lib/api/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/queries')>()
  return {
    ...actual,
    useSession: vi.fn(),
    useBaseOverview: vi.fn(),
    useCreateTable: vi.fn(),
    useManageTables: vi.fn(),
    useTableImpact: vi.fn(),
    useExportTemplate: vi.fn(),
    useRestoreTrash: vi.fn(),
    usePurgeTrash: vi.fn(),
  }
})

const view = (id: string, tableId: string, name: string, extra: Partial<View> = {}): View => ({
  id,
  tableId,
  name,
  kind: 'grid',
  personal: false,
  locked: false,
  config: {},
  ...extra,
})

const overview: BaseOverview = {
  base: {
    id: 'base-1',
    workspaceId: 'ws-1',
    name: 'Projects',
    icon: '',
    color: '#2457e6',
    createdAt: '2026-01-01T09:00:00.000Z',
    role: 'editor',
    capabilities: ['trash.restore', 'trash.purge'],
  },
  tables: [
    {
      id: 'table-1',
      baseId: 'base-1',
      name: 'Tasks',
      ordinal: 0,
      createdAt: '2026-01-01T09:00:00.000Z',
      views: [
        view('view-1', 'table-1', 'Grid'),
        view('view-2', 'table-1', 'Mine', { kind: 'list', personal: true }),
      ],
    },
    {
      id: 'table-2',
      baseId: 'base-1',
      name: 'Notes',
      ordinal: 1,
      createdAt: '2026-01-02T09:00:00.000Z',
      views: [view('view-3', 'table-2', 'Board', { kind: 'kanban', locked: true })],
    },
  ],
  trash: [
    {
      id: 'trash-1',
      kind: 'table',
      objectId: 'table-9',
      label: 'Archive',
      deletedAt: '2026-02-01T10:00:00.000Z',
    },
  ],
}

const copy: Table = {
  storage: { kind: 'standard', historyPerRecord: true, dedupe: false, retentionDays: null },
  id: 'table-copy',
  baseId: 'base-1',
  name: 'Notes copy',
  ordinal: 2,
  createdAt: '2026-03-01T09:00:00.000Z',
  fields: [],
  views: [],
}

vi.mock('../lib/api/pageList', () => ({
  usePageList: () => ({ data: [], error: null, isPending: false }),
  useCreatePage: () => ({ mutate: vi.fn(), isPending: false }),
  useReorderPages: () => ({ mutate: vi.fn() }),
}))

const mocked = vi.mocked(queries)

function mutation<T>(result?: T) {
  return {
    mutate: vi.fn(),
    mutateAsync: vi.fn(async () => result),
    isPending: false,
    error: null,
  }
}

// The addresses of the app, with stubs for the pages they lead to.
function TableStub() {
  return <p>table page</p>
}

async function renderOverview(path = '/bases/base-1') {
  const rootRoute = createRootRoute()
  const baseRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/bases/$baseId',
    component: () => {
      const { baseId } = baseRoute.useParams()
      return <BaseOverviewPage baseId={baseId} />
    },
  })
  const tableRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/bases/$baseId/tables/$tableId',
    component: TableStub,
  })
  const viewRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/bases/$baseId/tables/$tableId/views/$viewId',
    component: TableStub,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([baseRoute, tableRoute, viewRoute]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  render(
    <I18nProvider>
      <RouterProvider router={router} />
    </I18nProvider>,
  )
  // The router paints its first match asynchronously.
  await screen.findByText('Base overview')
  return router
}

describe('BaseOverviewPage', () => {
  beforeAll(() => {
    // The router restores scroll positions, which jsdom does not implement.
    window.scrollTo = () => {}
    if (typeof HTMLDialogElement !== 'undefined') {
      if (!HTMLDialogElement.prototype.showModal) {
        HTMLDialogElement.prototype.showModal = function showModal() {
          this.setAttribute('open', '')
        }
      }
      if (!HTMLDialogElement.prototype.close) {
        HTMLDialogElement.prototype.close = function close() {
          this.removeAttribute('open')
        }
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mocked.useTableImpact.mockReturnValue({
      data: { direct: [], transitive: [], total: 0 },
      isSuccess: true,
      isFetching: false,
    } as unknown as ReturnType<typeof queries.useTableImpact>)
    mocked.useSession.mockReturnValue({
      session: { user: { id: 'u1', name: 'Ada', email: 'ada@example.org' }, workspaces: [] },
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    mocked.useBaseOverview.mockReturnValue({
      data: overview,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useBaseOverview>)
    mocked.useCreateTable.mockReturnValue(
      mutation() as unknown as ReturnType<typeof queries.useCreateTable>,
    )
    mocked.useManageTables.mockReturnValue(
      mutation(copy) as unknown as ReturnType<typeof queries.useManageTables>,
    )
    mocked.useRestoreTrash.mockReturnValue(
      mutation({}) as unknown as ReturnType<typeof queries.useRestoreTrash>,
    )
    mocked.usePurgeTrash.mockReturnValue(
      mutation(undefined) as unknown as ReturnType<typeof queries.usePurgeTrash>,
    )
    mocked.useExportTemplate.mockReturnValue(
      mutation(undefined) as unknown as ReturnType<typeof queries.useExportTemplate>,
    )
  })

  it('links every table and every view to its own address, whatever their order', async () => {
    await renderOverview()

    expect(screen.getByRole('heading', { name: 'Projects' })).toBeTruthy()
    expect(screen.getByText('2 tables')).toBeTruthy()

    const tasks = screen.getByRole('link', { name: 'Open Tasks' })
    const notes = screen.getByRole('link', { name: 'Open Notes' })
    expect(tasks.getAttribute('href')).toBe('/bases/base-1/tables/table-1')
    expect(notes.getAttribute('href')).toBe('/bases/base-1/tables/table-2')

    // A view leads into its own table, also when that table is not the first.
    expect(screen.getByRole('link', { name: 'Grid' }).getAttribute('href')).toBe(
      '/bases/base-1/tables/table-1/views/view-1',
    )
    expect(screen.getByRole('link', { name: 'Mine (Personal view)' }).getAttribute('href')).toBe(
      '/bases/base-1/tables/table-1/views/view-2',
    )
    expect(
      screen.getByRole('link', { name: 'Board (Configuration locked)' }).getAttribute('href'),
    ).toBe('/bases/base-1/tables/table-2/views/view-3')

    // The table itself names its views; the second table has one.
    expect(screen.getByText('2 views')).toBeTruthy()
    expect(screen.getByText('1 views')).toBeTruthy()
  })

  // A menu that is still closing would be found by the next test.
  afterEach(cleanupMenus)

  it('renames a table through a dialog that starts from its current name', async () => {
    await renderOverview()
    const manage = vi.mocked(mocked.useManageTables(undefined).mutateAsync)

    openMenu('Actions for Tasks')
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename table' }))
    const dialog = await screen.findByRole('dialog')
    const input = within(dialog).getByLabelText('Table name') as HTMLInputElement
    expect(input.value).toBe('Tasks')
    fireEvent.change(input, { target: { value: 'Work' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(manage).toHaveBeenCalledWith({ kind: 'rename', tableId: 'table-1', name: 'Work' }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('asks whether a copy holds the records, and opens the copy', async () => {
    const router = await renderOverview()
    const manage = vi.mocked(mocked.useManageTables(undefined).mutateAsync)

    openMenu('Actions for Notes')
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Duplicate table' }))
    const dialog = await screen.findByRole('dialog')
    expect((within(dialog).getByLabelText('Table name') as HTMLInputElement).value).toBe(
      'Notes copy',
    )

    // The choice is explicit: records are left out unless they are chosen.
    const structure = within(dialog).getByLabelText(/Structure only/) as HTMLInputElement
    const records = within(dialog).getByLabelText(/Include records/) as HTMLInputElement
    expect(structure.checked).toBe(true)
    expect(records.checked).toBe(false)
    fireEvent.click(records)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() =>
      expect(manage).toHaveBeenCalledWith({
        kind: 'duplicate',
        tableId: 'table-2',
        name: 'Notes copy',
        includeRecords: true,
      }),
    )
    await waitFor(() =>
      expect(router.state.location.pathname).toBe('/bases/base-1/tables/table-copy'),
    )
    await waitFor(() => expect(screen.getByText('table page')).toBeTruthy())
  })

  it('copies the structure alone by default and keeps the dialog open when the server refuses', async () => {
    await renderOverview()
    const manage = vi.mocked(mocked.useManageTables(undefined).mutateAsync)
    manage.mockRejectedValueOnce(new Error('The name is already taken.'))

    openMenu('Actions for Tasks')
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Duplicate table' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() =>
      expect(manage).toHaveBeenCalledWith({
        kind: 'duplicate',
        tableId: 'table-1',
        name: 'Tasks copy',
        includeRecords: false,
      }),
    )
    await waitFor(() => expect(within(dialog).getByText('The name is already taken.')).toBeTruthy())
    expect(screen.getByRole('dialog')).toBe(dialog)
  })

  it('moves a table to the trash only after a confirmation', async () => {
    await renderOverview()
    const manage = vi.mocked(mocked.useManageTables(undefined).mutateAsync)

    openMenu('Actions for Notes')
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Move table to trash' }))
    const dialog = await screen.findByRole('dialog')
    expect(manage).not.toHaveBeenCalled()
    expect(within(dialog).getByText(/Move Notes to the trash\?/)).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Move table to trash' }))

    await waitFor(() => expect(manage).toHaveBeenCalledWith({ kind: 'trash', tableId: 'table-2' }))
  })

  it('moves tables up and down, within the ends of the list', async () => {
    await renderOverview()
    const manage = vi.mocked(mocked.useManageTables(undefined).mutateAsync)

    // The first table cannot move up, the last cannot move down.
    openMenu('Actions for Tasks')
    expect(screen.queryByRole('menuitem', { name: 'Move table up' })).toBeNull()
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Move table down' }))
    expect(manage).toHaveBeenCalledWith({ kind: 'reorder', ids: ['table-2', 'table-1'] })

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    manage.mockClear()
    openMenu('Actions for Notes')
    expect(screen.queryByRole('menuitem', { name: 'Move table down' })).toBeNull()
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Move table up' }))
    expect(manage).toHaveBeenCalledWith({ kind: 'reorder', ids: ['table-2', 'table-1'] })
  })

  it('brings what is in the trash back, or deletes it for good', async () => {
    await renderOverview()
    const restore = vi.mocked(mocked.useRestoreTrash(undefined).mutate)
    const purge = vi.mocked(mocked.usePurgeTrash(undefined).mutate)

    expect(screen.getByText('Archive')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }))
    expect(restore).toHaveBeenCalledWith('trash-1', expect.anything())
    fireEvent.click(screen.getByRole('button', { name: 'Delete permanently Archive' }))
    expect(purge).toHaveBeenCalledWith('trash-1', expect.anything())
  })

  it('exports the base as a template from the base actions menu', async () => {
    await renderOverview()
    const exportTemplate = vi.mocked(mocked.useExportTemplate().mutateAsync)

    openMenu('More base actions')
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Export as template' }))
    await waitFor(() =>
      expect(exportTemplate).toHaveBeenCalledWith({ baseId: 'base-1', includeRecords: false }),
    )
  })

  it('exports the base as a template with its records', async () => {
    await renderOverview()
    const exportTemplate = vi.mocked(mocked.useExportTemplate().mutateAsync)

    openMenu('More base actions')
    fireEvent.click(
      await screen.findByRole('menuitem', { name: 'Export as template with records' }),
    )
    await waitFor(() =>
      expect(exportTemplate).toHaveBeenCalledWith({ baseId: 'base-1', includeRecords: true }),
    )
  })

  it('opens a table that was created from the overview', async () => {
    const router = await renderOverview()
    const create = vi.mocked(mocked.useCreateTable(undefined).mutateAsync)
    create.mockResolvedValueOnce({ ...copy, id: 'table-new', name: 'Fresh' })

    fireEvent.click(screen.getByRole('button', { name: 'New table' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Table name'), {
      target: { value: ' Fresh ' },
    })
    fireEvent.submit(within(dialog).getByRole('textbox').closest('form') as HTMLElement)

    await waitFor(() => expect(create).toHaveBeenCalledWith({ name: 'Fresh' }))
    await waitFor(() =>
      expect(router.state.location.pathname).toBe('/bases/base-1/tables/table-new'),
    )
  })

  it('says what the server said when a name was refused', async () => {
    await renderOverview()
    mocked.useCreateTable.mockReturnValueOnce({
      ...mutation(undefined),
      error: new Error('The name must not be empty.'),
    } as unknown as ReturnType<typeof queries.useCreateTable>)

    fireEvent.click(screen.getByRole('button', { name: 'New table' }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() =>
      expect(within(dialog).getByText('The name must not be empty.')).toBeTruthy(),
    )
  })
})
