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
import type { Base, Template } from '../lib/api/generated'
import * as queries from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { cleanupMenus, openMenu } from '../test/menu'
import { WorkspacePage } from './WorkspacePage'

vi.mock('../components/AppShell', () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}))
vi.mock('../lib/realtime-context', () => ({ useWorkspaceRealtime: () => {} }))
vi.mock('../lib/api/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/queries')>()
  return {
    ...actual,
    useSession: vi.fn(),
    useBases: vi.fn(),
    useCreateBase: vi.fn(),
    useImportBase: vi.fn(),
    useUpdateBase: vi.fn(),
    useTrashBase: vi.fn(),
  }
})

const mocked = vi.mocked(queries)

const base: Base = {
  id: 'base-1',
  workspaceId: 'ws-1',
  name: 'Projects',
  icon: '',
  color: '#2457e6',
  createdAt: '2026-01-01T09:00:00.000Z',
}

const template: Template = {
  version: 1,
  name: 'Pipeline',
  includesRecords: true,
  tables: [
    {
      id: 't1',
      name: 'Deals',
      fields: [{ id: 'f1', name: 'Name', type: 'text' }],
      views: [{ id: 'v1', name: 'Grid', kind: 'grid' }],
      records: [{ id: 'r1', values: { f1: 'Apollo' } }],
    },
    { id: 't2', name: 'Companies', fields: [{ id: 'f2', name: 'Name', type: 'text' }], views: [] },
  ],
}

const owner = {
  id: 'ws-1',
  name: 'Home',
  role: 'owner' as const,
  capabilities: ['workspace.read', 'schema.edit', 'records.write', 'trash.restore'],
}

function mutation<T>(result?: T) {
  return {
    mutate: vi.fn(),
    mutateAsync: vi.fn(async () => result),
    isPending: false,
    error: null,
  }
}

// The workspace page at the list of bases.
async function renderWorkspace() {
  const rootRoute = createRootRoute()
  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/',
    component: WorkspacePage,
  })
  const baseRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/bases/$baseId',
    component: () => <p>overview page</p>,
  })
  const router = createRouter({
    routeTree: rootRoute.addChildren([indexRoute, baseRoute]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <I18nProvider>
      <RouterProvider router={router} />
    </I18nProvider>,
  )
  await screen.findByRole('heading', { name: 'Bases' })
  return router
}

async function openCreateDialog() {
  fireEvent.click(screen.getByRole('button', { name: 'New base' }))
  return screen.findByRole('dialog')
}

describe('WorkspacePage', () => {
  afterEach(cleanupMenus)

  beforeAll(() => {
    // The router restores scroll positions and the dialog element opens
    // itself, neither of which jsdom implements.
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
    mocked.useSession.mockReturnValue({
      session: {
        user: { id: 'u1', name: 'Ada', email: 'ada@example.org' },
        workspaces: [owner],
      },
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    mocked.useBases.mockReturnValue({
      data: [base],
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useBases>)
    mocked.useCreateBase.mockReturnValue(
      mutation(base) as unknown as ReturnType<typeof queries.useCreateBase>,
    )
    mocked.useImportBase.mockReturnValue(
      mutation({ ...base, id: 'base-imported' }) as unknown as ReturnType<
        typeof queries.useImportBase
      >,
    )
    mocked.useUpdateBase.mockReturnValue(
      mutation(base) as unknown as ReturnType<typeof queries.useUpdateBase>,
    )
    mocked.useTrashBase.mockReturnValue(
      mutation(undefined) as unknown as ReturnType<typeof queries.useTrashBase>,
    )
  })

  it('imports a template file as a new base, with its records when asked', async () => {
    const router = await renderWorkspace()
    const importBase = vi.mocked(mocked.useImportBase(undefined).mutateAsync)
    const dialog = await openCreateDialog()

    // Choosing a starter is replaced by the file, once one is read.
    expect(within(dialog).getByLabelText('Template')).toBeTruthy()
    const file = within(dialog).getByLabelText('Import a template file')
    fireEvent.change(file, {
      target: { files: [new File([JSON.stringify(template)], 'pipeline.deskdb-template.json')] },
    })

    const summary = await within(dialog).findByText('2 tables, 1 views')
    expect(summary).toBeTruthy()
    expect(within(dialog).queryByLabelText('Template')).toBeNull()
    // The base is called as the template was, and the records come along
    // only when asked for.
    expect((within(dialog).getByLabelText('Base name') as HTMLInputElement).value).toBe('Pipeline')
    const includeRecords = within(dialog).getByLabelText(
      'Include the records in the template',
    ) as HTMLInputElement
    expect(includeRecords.checked).toBe(false)

    fireEvent.submit(dialog.querySelector('form') as HTMLElement)
    await waitFor(() =>
      expect(importBase).toHaveBeenCalledWith({
        template,
        name: 'Pipeline',
        icon: undefined,
        color: '#2457e6',
        includeRecords: false,
      }),
    )
    await waitFor(() => expect(router.state.location.pathname).toBe('/bases/base-imported'))
  })

  it('imports the records only when the box is ticked', async () => {
    await renderWorkspace()
    const importBase = vi.mocked(mocked.useImportBase(undefined).mutateAsync)
    const dialog = await openCreateDialog()
    fireEvent.change(within(dialog).getByLabelText('Import a template file'), {
      target: { files: [new File([JSON.stringify(template)], 'pipeline.json')] },
    })
    fireEvent.click(await within(dialog).findByLabelText('Include the records in the template'))
    fireEvent.submit(dialog.querySelector('form') as HTMLElement)

    await waitFor(() =>
      expect(importBase).toHaveBeenCalledWith(expect.objectContaining({ includeRecords: true })),
    )
  })

  it('says so when the file is not a template, and imports nothing', async () => {
    await renderWorkspace()
    const importBase = vi.mocked(mocked.useImportBase(undefined).mutateAsync)
    const createBase = vi.mocked(mocked.useCreateBase(undefined).mutateAsync)
    const dialog = await openCreateDialog()
    fireEvent.change(within(dialog).getByLabelText('Import a template file'), {
      target: { files: [new File(['{"version": 7, "tables": []}'], 'other.json')] },
    })

    expect(await within(dialog).findByRole('alert')).toBeTruthy()
    expect(within(dialog).getByText('This file is not a template this app can read.')).toBeTruthy()
    // The starters are still there to choose from.
    expect(within(dialog).getByLabelText('Template')).toBeTruthy()

    fireEvent.submit(dialog.querySelector('form') as HTMLElement)
    await waitFor(() => expect(createBase).toHaveBeenCalledTimes(1))
    expect(importBase).not.toHaveBeenCalled()
  })

  it('keeps the actions of a base card in one menu, so the name has the room', async () => {
    await renderWorkspace()
    expect(screen.queryByRole('button', { name: /Rename Projects/ })).toBeNull()
    openMenu('Actions for Projects')
    const menu = await screen.findByRole('menu', { name: 'Actions for Projects' })
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual(['Connect an AI agent', 'Edit base', 'Move to trash'])
    // The name is a link with a title, wrapped at the card's edge.
    expect(screen.getByRole('heading', { name: 'Projects' }).getAttribute('title')).toBe('Projects')
  })

  it('offers a viewer the bases to open, and nothing to change', async () => {
    mocked.useSession.mockReturnValue({
      session: {
        user: { id: 'u2', name: 'Vic', email: 'vic@example.org' },
        workspaces: [{ ...owner, role: 'viewer', capabilities: ['workspace.read', 'data.export'] }],
      },
      loading: false,
      error: null,
    } as unknown as ReturnType<typeof queries.useSession>)
    await renderWorkspace()
    expect(screen.getByRole('link', { name: /Projects/ })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'New base' })).toBeNull()
    openMenu('Actions for Projects')
    const menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual(['Connect an AI agent'])
  })
})
