// @vitest-environment jsdom
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import axe from 'axe-core'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ToastProvider } from '../../components/Toast'
import * as list from '../../lib/api/pageList'
import { I18nProvider } from '../../lib/i18n'
import { PageAccessPicker } from './PageAccessPicker'
import { PagesMenu, PagesSection } from './PagesSidebar'

const useTemplate = vi.fn()
vi.mock('../../lib/api/pageTemplates', () => ({
  usePageTemplates: () => ({
    data: {
      canCreateTables: false,
      templates: [
        {
          id: 'task_tracker',
          name: 'Task tracker',
          icon: '',
          description: '',
          fits: true,
          uses: ['Work'],
          creates: [],
        },
        {
          id: 'crm',
          name: 'Small CRM',
          icon: '',
          description: '',
          fits: false,
          uses: [],
          creates: ['Deals', 'Contacts'],
        },
      ],
    },
    error: null,
  }),
  useCreateFromTemplate: () => ({ mutate: useTemplate, reset: vi.fn(), isPending: false }),
}))
vi.mock('../../lib/api/pageList', () => ({
  usePageList: vi.fn(),
  useCreatePage: vi.fn(),
  useReorderPages: vi.fn(),
  usePageAccess: vi.fn(),
}))
let role = 'editor'
vi.mock('../../lib/api/queries', () => ({
  useSession: () => ({ session: { user: { id: 'me' } } }),
  useBase: () => ({
    data: { workspaceId: 'w1', role, capabilities: ['page.write', 'page.access'] },
  }),
}))

const page = (
  id: string,
  name: string,
  more: Partial<list.PageSummary> = {},
): list.PageSummary => ({
  id,
  baseId: 'b1',
  name,
  icon: '',
  position: 0,
  access: 'base',
  version: 1,
  canEdit: true,
  ...more,
})

const reorder = vi.fn()
const create = vi.fn()
const save = vi.fn()

function stored(pages: list.PageSummary[]) {
  vi.mocked(list.usePageList).mockReturnValue({
    data: pages,
    error: null,
    isPending: false,
  } as never)
}

beforeEach(() => {
  // jsdom has no modal dialogs.
  HTMLDialogElement.prototype.showModal = function showModal(this: HTMLDialogElement) {
    this.open = true
  }
  role = 'editor'
  reorder.mockReset()
  create.mockReset()
  save.mockReset()
  vi.mocked(list.useReorderPages).mockReturnValue({ mutate: reorder } as never)
  vi.mocked(list.useCreatePage).mockReturnValue({
    mutate: create,
    reset: vi.fn(),
    isPending: false,
  } as never)
  vi.mocked(list.usePageAccess).mockReturnValue({
    mutate: save,
    isPending: false,
    error: null,
  } as never)
  stored([
    page('p1', 'Sales'),
    page('p2', 'Secret', { access: 'draft' }),
    page('p3', 'Board', {
      access: 'roles',
      problems: [
        { code: 'unknown_field', message: 'Block b1 names a field that is gone.' } as never,
      ],
    }),
  ])
})

async function show(node: ReactNode) {
  const root = createRootRoute()
  const index = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => <main>{node}</main>,
  })
  const router = createRouter({
    routeTree: root.addChildren([index]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const view = render(
    <I18nProvider>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </I18nProvider>,
  )
  await screen.findByRole('main')
  return view
}

describe('the pages of a base on its overview', () => {
  it('lists them in order and names those that no longer fit', async () => {
    const { container } = await show(<PagesSection baseId="b1" canWrite />)
    const attention = screen.getByRole('region', { name: 'Pages that need attention' })
    expect(within(attention).getByRole('link', { name: 'Board' })).toBeTruthy()
    expect(within(attention).getByText('Block b1 names a field that is gone.')).toBeTruthy()
    expect(within(attention).queryByRole('link', { name: 'Sales' })).toBeNull()
    expect(screen.getByText('Draft')).toBeTruthy()
    expect(screen.getByText('Chosen roles')).toBeTruthy()
    const results = await axe.run(container, { rules: { region: { enabled: false } } })
    expect(results.violations).toEqual([])
  })

  it('moves a page with the arrows and by dragging', async () => {
    await show(<PagesSection baseId="b1" canWrite />)
    fireEvent.click(screen.getByRole('button', { name: 'Move Secret up' }))
    expect(reorder).toHaveBeenLastCalledWith(['p2', 'p1', 'p3'], expect.anything())
    const rows = screen.getAllByRole('listitem').filter((row) => row.getAttribute('draggable'))
    fireEvent.dragStart(rows[0] as Element)
    fireEvent.drop(rows[2] as Element)
    expect(reorder).toHaveBeenLastCalledWith(['p2', 'p3', 'p1'], expect.anything())
  })

  it('keeps an arrow at the end of the list focusable, where it does nothing', async () => {
    await show(<PagesSection baseId="b1" canWrite />)
    const up = screen.getByRole('button', { name: 'Move Sales up' })
    expect(up.getAttribute('aria-disabled')).toBe('true')
    expect((up as HTMLButtonElement).disabled).toBe(false)
    fireEvent.click(up)
    expect(reorder).not.toHaveBeenCalled()
  })

  it('offers a reader nothing to change', async () => {
    stored([page('p1', 'Sales', { canEdit: false })])
    await show(<PagesSection baseId="b1" canWrite={false} />)
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('makes a new page from the menu', async () => {
    await show(<PagesMenu baseId="b1" canWrite />)
    fireEvent.click(screen.getByRole('button', { name: 'Pages' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'New page' }))
    fireEvent.click(await screen.findByRole('button', { name: /Blank page/, hidden: true }))
    await waitFor(() => expect(create).toHaveBeenCalledWith('New page', expect.anything()))
  })

  it('makes one page for two clicks', async () => {
    await show(<PagesSection baseId="b1" canWrite />)
    fireEvent.click(screen.getByRole('button', { name: 'New page' }))
    const blank = await screen.findByRole('button', { name: /Blank page/, hidden: true })
    fireEvent.click(blank)
    fireEvent.click(blank)
    expect(create).toHaveBeenCalledTimes(1)
  })

  it('says inside the dialog why no page was made', async () => {
    vi.mocked(list.useCreatePage).mockReturnValue({
      mutate: create,
      reset: vi.fn(),
      isPending: false,
      error: new Error('A base can have at most 100 pages.'),
    } as never)
    await show(<PagesSection baseId="b1" canWrite />)
    fireEvent.click(screen.getByRole('button', { name: 'New page' }))
    const dialog = await screen.findByRole('dialog', { hidden: true })
    expect((await within(dialog).findByRole('alert', { hidden: true })).textContent).toContain(
      'at most 100 pages',
    )
  })
})

describe('a new page from a template', () => {
  it('uses the tables that fit and keeps creating tables to those who may', async () => {
    await show(<PagesSection baseId="b1" canWrite />)
    fireEvent.click(screen.getByRole('button', { name: 'New page' }))
    const fits = await screen.findByRole('button', {
      name: /Task tracker.*Uses Work/,
      hidden: true,
    })
    const other = screen.getByRole('button', { name: /Small CRM.*Needs tables/, hidden: true })
    expect((other as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(fits)
    expect(useTemplate).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'task_tracker' }),
      expect.anything(),
    )
  })
})

describe('who sees a page', () => {
  const shown = { id: 'p1', baseId: 'b1', access: 'base', createdBy: 'other' } as const

  it('keeps the role of the person when it limits the page', async () => {
    await show(<PageAccessPicker page={shown} />)
    expect(screen.queryByRole('option', { name: 'Only me (draft)' })).toBeNull()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'roles' } })
    // An arrow key on the list changes nothing by itself.
    expect(save).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Change access' }))
    expect(save).toHaveBeenCalledWith({ access: 'roles', roles: ['editor'] })
  })

  it('adds and removes roles', async () => {
    await show(<PageAccessPicker page={{ ...shown, access: 'roles', roles: ['editor'] }} />)
    expect((screen.getByRole('checkbox', { name: 'Editors' }) as HTMLInputElement).disabled).toBe(
      true,
    )
    fireEvent.click(screen.getByRole('checkbox', { name: 'Viewers' }))
    expect(save).toHaveBeenCalledWith({ access: 'roles', roles: ['editor', 'viewer'] })
  })
})
