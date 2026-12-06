import { useNavigate } from '@tanstack/react-router'
import { ArrowLeft, Check, CircleDot, Settings } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import {
  groupNotifications,
  type Notification,
  type NotificationChannel,
  type NotificationGroup,
  type NotificationKind,
  useMarkAllNotificationsRead,
  useMarkNotification,
  useNotificationPreferences,
  useNotifications,
  useUpdateNotificationPreference,
} from '../lib/api/notifications'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

export type NotificationsView = 'inbox' | 'preferences'

const channels: readonly NotificationChannel[] = ['inApp', 'email', 'off']

const linkButton =
  'inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

/** What happened, in words: "Ada mentioned you". */
export function notificationHeadline(n: Notification, t: Messages): string {
  const actor = n.actor?.name || t.notificationSomeone
  switch (n.kind) {
    case 'mention':
      return fill(t.notificationMention, { actor })
    case 'comment':
      return fill(t.notificationComment, { actor })
    case 'invitation':
      return fill(t.notificationInvitation, { actor, workspace: n.workspace?.name ?? '' })
    case 'automationFailed':
      return t.notificationAutomationFailed
    case 'aiPersonalOff':
      return t.notificationAIPersonalOff
    default:
      return t.notificationAutomationNotify
  }
}

function kindLabel(kind: NotificationKind, t: Messages): string {
  switch (kind) {
    case 'mention':
      return t.notificationKindMention
    case 'comment':
      return t.notificationKindComment
    case 'invitation':
      return t.notificationKindInvitation
    case 'automationFailed':
      return t.notificationKindAutomationFailed
    case 'aiPersonalOff':
      return t.notificationKindAIPersonalOff
    default:
      return t.notificationKindAutomationNotify
  }
}

function channelLabel(channel: NotificationChannel, t: Messages): string {
  return channel === 'inApp'
    ? t.notificationChannelInApp
    : channel === 'email'
      ? t.notificationChannelEmail
      : t.notificationChannelOff
}

/** The inbox in a side panel, and the user's notification settings behind it. */
export function NotificationsPanel({
  open,
  onClose,
  initialView = 'inbox',
  onOpenSecurity,
}: {
  open: boolean
  onClose: () => void
  initialView?: NotificationsView
  /** Opens the account settings, where two-factor authentication is set up. */
  onOpenSecurity?: () => void
}) {
  const { t } = useI18n()
  const [view, setView] = useState<NotificationsView>(initialView)

  useEffect(() => {
    if (open) setView(initialView)
  }, [open, initialView])

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={view === 'inbox' ? t.notifications : t.notificationsPreferences}
      closeLabel={t.close}
      placement="right"
    >
      {view === 'inbox' ? (
        <Inbox
          open={open}
          onClose={onClose}
          onPreferences={() => setView('preferences')}
          onOpenSecurity={onOpenSecurity}
        />
      ) : (
        <Preferences open={open} onBack={() => setView('inbox')} />
      )}
    </Modal>
  )
}

function Inbox({
  open,
  onClose,
  onPreferences,
  onOpenSecurity,
}: {
  open: boolean
  onClose: () => void
  onPreferences: () => void
  onOpenSecurity?: () => void
}) {
  const { t } = useI18n()
  const navigate = useNavigate()
  const list = useNotifications(open)
  const mark = useMarkNotification()
  const markAll = useMarkAllNotificationsRead()

  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items ?? []) ?? [], [list.data])
  const groups = useMemo(() => groupNotifications(items), [items])
  const unread = list.data?.pages[0]?.unreadCount ?? 0
  // Items from workspaces that require two-factor authentication stay hidden
  // from a session without it. The server counts them in twoFactorHidden.
  const hidden = list.data?.pages[0]?.twoFactorHidden ?? 0

  const setRead = (group: NotificationGroup, read: boolean) => {
    for (const n of group.items) {
      if (n.read !== read) mark.mutate({ id: n.id, read })
    }
  }

  const openGroup = (group: NotificationGroup) => {
    const latest = group.items[0]
    if (!latest?.link) return
    setRead(group, true)
    onClose()
    void navigate({ href: latest.link })
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs text-[var(--db-text-muted)]" aria-live="polite">
          {fill(t.notificationsUnreadCount, { count: unread })}
        </span>
        <div className="flex items-center gap-1">
          <button
            type="button"
            className={linkButton}
            disabled={unread === 0 || markAll.isPending}
            onClick={() => markAll.mutate()}
          >
            <Check aria-hidden="true" className="h-3.5 w-3.5" />
            {t.notificationsMarkAllRead}
          </button>
          <button type="button" className={linkButton} onClick={onPreferences}>
            <Settings aria-hidden="true" className="h-3.5 w-3.5" />
            {t.notificationsPreferences}
          </button>
        </div>
      </div>

      {hidden > 0 ? (
        <p
          role="status"
          className="rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 py-2 text-xs text-[var(--db-text-muted)]"
        >
          {fill(t.notificationsTwoFactorHidden, { count: hidden })}{' '}
          {onOpenSecurity ? (
            <button
              type="button"
              className="font-medium text-[var(--db-accent)] underline"
              onClick={() => {
                onClose()
                onOpenSecurity()
              }}
            >
              {t.notificationsTwoFactorSetUp}
            </button>
          ) : null}
        </p>
      ) : null}

      {list.isPending ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : groups.length === 0 ? (
        <p className="py-8 text-center text-sm text-[var(--db-text-muted)]">
          {t.notificationsEmpty}
        </p>
      ) : (
        <ul className="flex flex-col gap-2">
          {groups.map((group) => (
            <InboxEntry
              key={group.key}
              group={group}
              onOpen={() => openGroup(group)}
              onToggleRead={(read) => setRead(group, read)}
            />
          ))}
        </ul>
      )}

      {list.hasNextPage ? (
        <button
          type="button"
          className={`${linkButton} self-center`}
          disabled={list.isFetchingNextPage}
          onClick={() => void list.fetchNextPage()}
        >
          {t.notificationsShowOlder}
        </button>
      ) : null}
    </div>
  )
}

function InboxEntry({
  group,
  onOpen,
  onToggleRead,
}: {
  group: NotificationGroup
  onOpen: () => void
  onToggleRead: (read: boolean) => void
}) {
  const { t, locale } = useI18n()
  const latest = group.items[0]
  if (!latest) return null
  const unread = group.items.some((n) => !n.read)
  const more = group.items.length - 1
  const when = new Date(latest.createdAt).toLocaleString(locale, {
    dateStyle: 'medium',
    timeStyle: 'short',
  })

  const body = latest.available ? (
    <>
      <span className="block text-sm font-medium">{notificationHeadline(latest, t)}</span>
      <span className="block truncate text-sm">{latest.title}</span>
      {latest.excerpt ? (
        <span className="mt-0.5 line-clamp-2 block text-xs text-[var(--db-text-muted)]">
          {latest.excerpt}
        </span>
      ) : null}
      <span className="mt-1 block text-[11px] text-[var(--db-text-muted)]">
        {latest.workspace?.name} · {when}
        {more > 0 ? ` · ${fill(t.notificationsGroupMore, { count: more })}` : ''}
      </span>
    </>
  ) : (
    <>
      <span className="block text-sm text-[var(--db-text-muted)] italic">
        {t.notificationsUnavailable}
      </span>
      <span className="mt-1 block text-[11px] text-[var(--db-text-muted)]">{when}</span>
    </>
  )

  return (
    <li
      className={`flex items-start gap-2 rounded-lg border p-3 ${
        unread
          ? 'border-[var(--db-accent)]/40 bg-[var(--db-accent-soft)]'
          : 'border-[var(--db-border-subtle)]'
      }`}
    >
      {latest.available && latest.link ? (
        <button
          type="button"
          onClick={onOpen}
          className="min-w-0 flex-1 rounded text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          {body}
        </button>
      ) : (
        <div className="min-w-0 flex-1">{body}</div>
      )}
      <button
        type="button"
        onClick={() => onToggleRead(unread)}
        aria-label={unread ? t.notificationsMarkRead : t.notificationsMarkUnread}
        title={unread ? t.notificationsMarkRead : t.notificationsMarkUnread}
        className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
      >
        {unread ? (
          <CircleDot aria-hidden="true" className="h-4 w-4 text-[var(--db-accent)]" />
        ) : (
          <Check aria-hidden="true" className="h-4 w-4" />
        )}
      </button>
    </li>
  )
}

function Preferences({ open, onBack }: { open: boolean; onBack: () => void }) {
  const { t } = useI18n()
  const prefs = useNotificationPreferences(open)
  const update = useUpdateNotificationPreference()

  return (
    <div className="flex flex-col gap-4">
      <button type="button" className={`${linkButton} self-start`} onClick={onBack}>
        <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
        {t.notificationsBack}
      </button>
      <p className="text-xs text-[var(--db-text-muted)]">{t.notificationPreferencesHint}</p>
      {prefs.isPending ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : (
        <ul className="flex flex-col gap-3">
          {(prefs.data ?? []).map((p) => (
            <li key={p.kind} className="flex flex-wrap items-center justify-between gap-2">
              <label htmlFor={`notify-${p.kind}`} className="text-sm">
                {kindLabel(p.kind, t)}
              </label>
              <select
                id={`notify-${p.kind}`}
                value={p.channel}
                disabled={update.isPending}
                onChange={(e) =>
                  update.mutate({ kind: p.kind, channel: e.target.value as NotificationChannel })
                }
                className="rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1 text-xs"
              >
                {channels.map((c) => (
                  <option key={c} value={c}>
                    {channelLabel(c, t)}
                  </option>
                ))}
              </select>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
