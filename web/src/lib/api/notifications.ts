// The inbox: notifications, their unread count, and how the user wants to hear about each kind.
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  countUnreadNotifications,
  getNotificationPreferences,
  listNotifications,
  markAllNotificationsRead,
  markNotification,
  type Notification,
  type NotificationPreference,
  type NotificationPreferenceState,
  type NotificationsPage,
  unsubscribeFromNotificationEmail,
  updateNotificationPreferences,
} from './generated'

export type { Notification, NotificationPreference, NotificationPreferenceState, NotificationsPage }

export type NotificationKind = Notification['kind']
export type NotificationChannel = NotificationPreference['channel']

export const notificationKeys = {
  all: ['notifications'] as const,
  list: ['notifications', 'list'] as const,
  unread: ['notifications', 'unread'] as const,
  preferences: ['notifications', 'preferences'] as const,
}

const pageSize = 30

/** The inbox, newest first, a page at a time. */
export function useNotifications(enabled: boolean) {
  return useInfiniteQuery({
    queryKey: notificationKeys.list,
    queryFn: async ({ pageParam }) =>
      unwrap(
        listNotifications({
          query: { limit: pageSize, ...(pageParam ? { cursor: pageParam } : {}) },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last: NotificationsPage) => last.nextCursor || undefined,
    enabled,
  })
}

/** How many notifications are unread, for the badge on the bell. */
export function useUnreadNotifications(enabled: boolean) {
  return useQuery({
    queryKey: notificationKeys.unread,
    queryFn: async () => unwrap(countUnreadNotifications()),
    select: (data) => data.unreadCount,
    enabled,
  })
}

/** Marks one notification read or unread. */
export function useMarkNotification() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, read }: { id: string; read: boolean }) =>
      unwrap(markNotification({ path: { notificationId: id }, body: { read } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
  })
}

/** Marks every notification read. */
export function useMarkAllNotificationsRead() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(markAllNotificationsRead()),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
  })
}

/** The user's channel for every kind of notification. */
export function useNotificationPreferences(enabled: boolean) {
  return useQuery({
    queryKey: notificationKeys.preferences,
    queryFn: async () => unwrap(getNotificationPreferences()),
    select: (data) => data.preferences ?? [],
    enabled,
  })
}

/** Changes the channel of one kind. */
export function useUpdateNotificationPreference() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (preference: NotificationPreference) =>
      unwrap(updateNotificationPreferences({ body: { preferences: [preference] } })),
    onSuccess: (data) => queryClient.setQueryData(notificationKeys.preferences, data),
  })
}

/** Follows the unsubscribe link of a digest. It needs no session. */
export function useUnsubscribe() {
  return useMutation({
    mutationFn: async ({ token, all }: { token: string; all: boolean }) =>
      unwrap(unsubscribeFromNotificationEmail({ body: { token, all } })),
  })
}

export interface NotificationGroup {
  key: string
  items: Notification[]
}

/**
 * Puts notifications about the same object next to each other, in the order the newest of each
 * group arrived. The inbox shows a group as one entry with its latest message.
 */
export function groupNotifications(items: readonly Notification[]): NotificationGroup[] {
  const groups = new Map<string, NotificationGroup>()
  for (const item of items) {
    let group = groups.get(item.group)
    if (!group) {
      group = { key: item.group, items: [] }
      groups.set(item.group, group)
    }
    group.items.push(item)
  }
  return [...groups.values()]
}
