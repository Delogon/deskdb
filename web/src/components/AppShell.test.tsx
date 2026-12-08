import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { AppShell } from './AppShell'

const signOut = vi.fn()
const setTheme = vi.fn()
const setScreenReaderMode = vi.fn()

vi.mock('../lib/api/queries', () => ({
  useSession: () => ({
    session: {
      user: { id: 'u1', name: 'Ada Lovelace', email: 'ada@example.test', isAdmin: true },
      workspaces: [{ id: 'ws-1', name: 'Home' }],
    },
  }),
  useBases: () => ({ data: [] }),
  useBaseSearch: () => ({ data: undefined }),
  useSignOut: () => ({ mutate: signOut }),
}))
vi.mock('../lib/api/notifications', () => ({ useUnreadNotifications: () => ({ data: 3 }) }))
vi.mock('../lib/api/searchMeaning', () => ({
  useSearchModes: () => ({ data: undefined }),
  useSearchMode: () => ['keyword', vi.fn()],
}))
vi.mock('../lib/permissions', () => ({ usePermissions: () => ({ can: () => true }) }))
vi.mock('../lib/realtime-context', () => ({
  useInboxRealtime: () => {},
  useRealtimeState: () => 'open',
}))
vi.mock('../lib/theme', () => ({ useTheme: () => ({ theme: 'system', setTheme }) }))
vi.mock('../lib/a11y', () => ({
  useA11y: () => ({ screenReaderMode: false, setScreenReaderMode }),
}))
vi.mock('../lib/useLocalePreference', () => ({ useLocalePreference: () => vi.fn() }))
vi.mock('./Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))
vi.mock('./CommandPalette', () => ({ CommandPalette: () => null }))
vi.mock('./NotificationsPanel', () => ({
  NotificationsPanel: ({ open }: { open: boolean }) =>
    open ? <div>notifications open</div> : null,
}))
vi.mock('./MembersModal', () => ({
  MembersModal: ({ open }: { open: boolean }) => (open ? <div>members open</div> : null),
}))
vi.mock('./AuditLogModal', () => ({
  AuditLogModal: ({ open }: { open: boolean }) => (open ? <div>audit open</div> : null),
}))
vi.mock('./TrashModal', () => ({
  TrashModal: ({ open }: { open: boolean }) => (open ? <div>trash open</div> : null),
}))
vi.mock('./ApiTokensModal', () => ({
  ApiTokensModal: ({ open }: { open: boolean }) => (open ? <div>tokens open</div> : null),
}))
vi.mock('./AccountModal', () => ({
  AccountModal: ({ open }: { open: boolean }) => (open ? <div>account open</div> : null),
}))
vi.mock('./ConnectAgentModal', () => ({ ConnectAgentModal: () => null }))
vi.mock('./WorkspaceAiModal', () => ({ WorkspaceAiModal: () => null }))
vi.mock('./WorkspaceTimeZoneModal', () => ({ WorkspaceTimeZoneModal: () => null }))
vi.mock('./AlertBanner', () => ({ AlertBanner: () => null }))
vi.mock('./ReadOnlyBanner', () => ({ ReadOnlyBanner: () => null }))

function setViewport(desktop: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: desktop && query.includes('min-width'),
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia
}

async function renderShell() {
  const root = createRootRoute({
    component: () => (
      <I18nProvider>
        <AppShell workspaceId="ws-1">
          <p>content</p>
        </AppShell>
      </I18nProvider>
    ),
  })
  const index = createRoute({ getParentRoute: () => root, path: '/' })
  const router = createRouter({
    routeTree: root.addChildren([index]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(<RouterProvider router={router} />)
  await screen.findByText('content')
}

async function pick(
  trigger: string | RegExp,
  item: string,
  role: 'menuitem' | 'menuitemcheckbox' = 'menuitem',
) {
  fireEvent.click(screen.getByRole('button', { name: trigger }))
  fireEvent.click(await screen.findByRole(role, { name: item }))
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
}

describe('AppShell header on desktop', () => {
  beforeEach(() => setViewport(true))
  afterEach(() => vi.clearAllMocks())

  it('keeps search, notifications and admin, and groups the rest in two menus', async () => {
    await renderShell()
    expect(screen.getByRole('button', { name: /^Search/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: /^Notifications/ })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Admin' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Workspace menu' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'AL, Account' })).toBeTruthy()
    // These now live in menus.
    for (const name of ['Members', 'Trash', 'Audit log', 'API tokens', 'Sign out']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
  })

  it('opens members, audit log and trash from the workspace menu', async () => {
    await renderShell()
    await pick('Workspace menu', 'Members')
    expect(await screen.findByText('members open')).toBeTruthy()
    await pick('Workspace menu', 'Audit log')
    expect(await screen.findByText('audit open')).toBeTruthy()
    await pick('Workspace menu', 'Trash')
    expect(await screen.findByText('trash open')).toBeTruthy()
  })

  it('offers account settings, tokens, screen reader mode, theme, language and sign out', async () => {
    await renderShell()
    await pick('AL, Account', 'API tokens')
    expect(await screen.findByText('tokens open')).toBeTruthy()
    await pick('AL, Account', 'Account')
    expect(await screen.findByText('account open')).toBeTruthy()
    await pick('AL, Account', 'Screen reader mode', 'menuitemcheckbox')
    expect(setScreenReaderMode).toHaveBeenCalledWith(true)
    fireEvent.click(screen.getByRole('button', { name: 'AL, Account' }))
    const menu = await screen.findByRole('menu')
    expect(within(menu).getByRole('menuitemradio', { name: 'Light theme' })).toBeTruthy()
    expect(within(menu).getByRole('menuitemradio', { name: 'English' })).toBeTruthy()
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Sign out' }))
    await waitFor(() => expect(signOut).toHaveBeenCalled())
  })
})

describe('AppShell header on a phone', () => {
  beforeEach(() => setViewport(false))
  afterEach(() => vi.clearAllMocks())

  it('shows the logo, workspace, search and one menu button', async () => {
    await renderShell()
    expect(screen.getByRole('link', { name: 'DeskDB' })).toBeTruthy()
    expect(screen.getByRole('combobox', { name: 'Workspace' })).toBeTruthy()
    expect(screen.getByRole('button', { name: /^Search/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Menu' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Workspace menu' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Notifications/ })).toBeNull()
  })

  it('reaches every action from the menu', async () => {
    await renderShell()
    await pick('Menu', 'Members')
    expect(await screen.findByText('members open')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Menu' }))
    const menu = await screen.findByRole('menu')
    for (const name of [
      /^Notifications/,
      'Admin',
      'Audit log',
      'Trash',
      'API tokens',
      'Sign out',
    ]) {
      expect(within(menu).getByRole('menuitem', { name })).toBeTruthy()
    }
  })
})
