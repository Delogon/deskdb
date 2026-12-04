import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  groupNotifications,
  type Notification,
  useMarkAllNotificationsRead,
  useMarkNotification,
  useNotificationPreferences,
  useNotifications,
  useUpdateNotificationPreference,
} from '../lib/api/notifications'
import { I18nProvider } from '../lib/i18n'
import { NotificationsPanel } from './NotificationsPanel'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))

vi.mock('../lib/api/notifications', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/notifications')>()
  return {
    ...actual,
    useNotifications: vi.fn(),
    useMarkNotification: vi.fn(),
    useMarkAllNotificationsRead: vi.fn(),
    useNotificationPreferences: vi.fn(),
    useUpdateNotificationPreference: vi.fn(),
  }
})

const record = 'record:r-1'

function entry(over: Partial<Notification>): Notification {
  return {
    id: 'n-1',
    kind: 'mention',
    read: false,
    createdAt: '2026-12-04T10:00:00Z',
    available: true,
    group: record,
    title: 'Launch',
    excerpt: 'Can you look at this?',
    actor: { id: 'u-1', name: 'Ada' },
    workspace: { id: 'ws-1', name: 'Home' },
    link: '/bases/b-1/tables/t-1?record=r-1',
    ...over,
  }
}

const items: Notification[] = [
  entry({ id: 'n-3' }),
  entry({ id: 'n-2', excerpt: 'Older', read: true }),
  entry({
    id: 'n-1',
    available: false,
    group: 'notification:n-1',
    title: '',
    excerpt: '',
    actor: undefined,
    workspace: undefined,
    link: undefined,
  }),
]

const mark = vi.fn()
const markAll = vi.fn()
const update = vi.fn()

function renderPanel(view: 'inbox' | 'preferences' = 'inbox') {
  render(
    <I18nProvider>
      <NotificationsPanel open onClose={() => {}} initialView={view} />
    </I18nProvider>,
  )
}

describe('groupNotifications', () => {
  it('keeps entries about the same object together, newest group first', () => {
    const groups = groupNotifications(items)
    expect(groups.map((g) => g.key)).toEqual([record, 'notification:n-1'])
    expect(groups[0]?.items.map((n) => n.id)).toEqual(['n-3', 'n-2'])
  })
})

describe('NotificationsPanel', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    navigate.mockReset()
    mark.mockReset()
    markAll.mockReset()
    update.mockReset()
    vi.mocked(useNotifications).mockReturnValue({
      data: { pages: [{ items, unreadCount: 2 }], pageParams: [''] },
      isPending: false,
      hasNextPage: false,
    } as unknown as ReturnType<typeof useNotifications>)
    vi.mocked(useMarkNotification).mockReturnValue({
      mutate: mark,
    } as unknown as ReturnType<typeof useMarkNotification>)
    vi.mocked(useMarkAllNotificationsRead).mockReturnValue({
      mutate: markAll,
      isPending: false,
    } as unknown as ReturnType<typeof useMarkAllNotificationsRead>)
    vi.mocked(useNotificationPreferences).mockReturnValue({
      data: [
        { kind: 'mention', channel: 'email', default: 'email' },
        { kind: 'comment', channel: 'inApp', default: 'inApp' },
      ],
      isPending: false,
    } as unknown as ReturnType<typeof useNotificationPreferences>)
    vi.mocked(useUpdateNotificationPreference).mockReturnValue({
      mutate: update,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNotificationPreference>)
  })

  it('hints at hidden two-factor notifications and links to the account settings', () => {
    vi.mocked(useNotifications).mockReturnValue({
      data: { pages: [{ items, unreadCount: 2, twoFactorHidden: 3 }], pageParams: [''] },
      isPending: false,
      hasNextPage: false,
    } as unknown as ReturnType<typeof useNotifications>)
    const onOpenSecurity = vi.fn()
    render(
      <I18nProvider>
        <NotificationsPanel open onClose={() => {}} onOpenSecurity={onOpenSecurity} />
      </I18nProvider>,
    )
    expect(screen.getByText(/3 notifications from workspaces that require two-factor/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Set up two-factor authentication' }))
    expect(onOpenSecurity).toHaveBeenCalled()
  })

  it('shows no hint when nothing is hidden', () => {
    renderPanel()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('shows grouped entries and opens the record they are about', () => {
    renderPanel()
    expect(screen.getByText('2 unread')).toBeTruthy()
    expect(screen.getByText('Ada mentioned you')).toBeTruthy()
    expect(screen.getByText('Can you look at this?')).toBeTruthy()
    expect(screen.queryByText('Older')).toBeNull()
    expect(screen.getByText(/\+1 more/)).toBeTruthy()

    fireEvent.click(screen.getByText('Launch'))
    expect(mark).toHaveBeenCalledWith({ id: 'n-3', read: true })
    expect(mark).toHaveBeenCalledTimes(1)
    expect(navigate).toHaveBeenCalledWith({ href: '/bases/b-1/tables/t-1?record=r-1' })
  })

  it('shows nothing of an entry the user can no longer see', () => {
    renderPanel()
    expect(screen.getByText('You no longer have access to this.')).toBeTruthy()
    // It has no link to follow, but can still be marked read.
    const buttons = screen.getAllByRole('button', { name: 'Mark as read' })
    expect(buttons).toHaveLength(2)
    const last = buttons[1]
    if (last) fireEvent.click(last)
    expect(mark).toHaveBeenCalledWith({ id: 'n-1', read: true })
    expect(navigate).not.toHaveBeenCalled()
  })

  it('marks everything read', () => {
    renderPanel()
    fireEvent.click(screen.getByRole('button', { name: 'Mark all as read' }))
    expect(markAll).toHaveBeenCalled()
  })

  it('changes how the user hears about a kind', () => {
    renderPanel('preferences')
    const mentions = screen.getByLabelText('Mentions') as HTMLSelectElement
    expect(mentions.value).toBe('email')
    fireEvent.change(mentions, { target: { value: 'off' } })
    expect(update).toHaveBeenCalledWith({ kind: 'mention', channel: 'off' })
  })
})
