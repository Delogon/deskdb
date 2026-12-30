import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../lib/i18n'
import type { Permissions } from '../../lib/permissions'
import { TableTabBar } from './TableTabBar'

vi.mock('../../lib/api/queries', () => ({
  useSession: () => ({ session: { user: { id: 'u1', name: 'Ada Lovelace' } } }),
}))
vi.mock('../../components/PermissionsModal', () => ({ PermissionsModal: () => null }))
vi.mock('../../components/PersonalDataModal', () => ({ PersonalDataModal: () => null }))
vi.mock('../../components/PersonalHiddenNotice', () => ({ PersonalHiddenNotice: () => null }))
vi.mock('../../components/SqlAccess', () => ({ SqlAccessButton: () => null }))
vi.mock('../../components/TableActions', () => ({ TableActions: () => null }))
vi.mock('../../components/TimeSeriesHint', () => ({ TimeSeriesHint: () => null }))

const permissions = { readOnly: false, can: () => false } as unknown as Permissions
const base = { id: 'b1', name: 'Strategy and planning', icon: '', color: '#2457e6' }
const tables = [
  { id: 't1', name: 'Projects' },
  { id: 't2', name: 'Tasks' },
]

function setViewport(desktop: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: desktop,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia
}

async function renderBar() {
  const root = createRootRoute({
    component: () => (
      <I18nProvider>
        <TableTabBar
          baseId="b1"
          // biome-ignore lint/suspicious/noExplicitAny: a partial base is enough here
          base={base as any}
          // biome-ignore lint/suspicious/noExplicitAny: partial table summaries are enough here
          tables={tables as any}
          activeTableId="t2"
          permissions={permissions}
          canEditSchema={false}
          presence={[
            { id: 'u1', name: 'Ada Lovelace' },
            { id: 'u2', name: 'Grace Hopper' },
          ]}
          tableIsEmpty={false}
          actions={{
            pending: false,
            onRename: async () => {},
            onDuplicate: async () => {},
            onTrash: async () => {},
          }}
          onNewTable={() => {}}
        />
      </I18nProvider>
    ),
  })
  const index = createRoute({ getParentRoute: () => root, path: '/' })
  const router = createRouter({
    routeTree: root.addChildren([index]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(<RouterProvider router={router} />)
  await screen.findByText('Strategy and planning')
}

describe('TableTabBar', () => {
  afterEach(() => vi.clearAllMocks())

  it('lists the tables as tabs on a desktop and shows who is here', async () => {
    setViewport(true)
    await renderBar()
    expect(screen.getByRole('link', { name: 'Projects' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Tasks' }).getAttribute('aria-current')).toBe('page')
    expect(screen.queryByRole('button', { name: /^Tables of this base/ })).toBeNull()
    expect(screen.getByRole('img', { name: 'Grace Hopper' })).toBeTruthy()
    expect(screen.getByRole('img', { name: 'Ada Lovelace' })).toBeTruthy()
  })

  it('keeps the picker where a row of tabs would have no room, as at 768 pixels', async () => {
    window.matchMedia = ((query: string) => ({
      matches: Number(/min-width: (\d+)px/.exec(query)?.[1]) <= 768,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia
    await renderBar()
    expect(screen.getByRole('button', { name: 'Tables of this base: Tasks' })).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Projects' })).toBeNull()
  })

  it('swaps the tabs for a table picker on a phone, with the open table marked', async () => {
    setViewport(false)
    await renderBar()
    expect(screen.queryByRole('link', { name: 'Projects' })).toBeNull()
    expect(screen.getByText('Strategy and planning')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Tables of this base: Tasks' }))
    const current = await screen.findByRole('menuitemradio', { name: 'Tasks' })
    expect(current.getAttribute('aria-checked')).toBe('true')
    expect(
      screen.getByRole('menuitemradio', { name: 'Projects' }).getAttribute('aria-checked'),
    ).toBe('false')
  })
})
