// Instance alerts (M5-S05): the banner for instance admins and the admin
// panel's Alerts section.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AlertOverview,
  type AlertView,
  acknowledgeAdminAlert,
  type ChannelSettings,
  type ChannelsSaved,
  type ChannelTest,
  type ChannelUpdate,
  getAdminAlertChannels,
  listAdminAlerts,
  testAdminAlertChannels,
  updateAdminAlertChannels,
} from './generated'

export type { AlertOverview, AlertView, ChannelSettings, ChannelsSaved, ChannelTest, ChannelUpdate }

/** The query key the realtime push invalidates when the alerts change. */
export const alertKeys = {
  all: ['admin', 'alerts'] as const,
  channels: ['admin', 'alerts', 'channels'] as const,
}

/**
 * The open and cleared alerts. Only an instance admin may ask: pass false for
 * anybody else and nothing is requested.
 */
export function useAdminAlerts(enabled = true) {
  return useQuery({
    queryKey: alertKeys.all,
    queryFn: async () => unwrap(listAdminAlerts()),
    enabled,
    // The realtime push makes the banner appear at once; this is the fallback.
    refetchInterval: 60_000,
  })
}

/** Open alerts that nobody has acknowledged yet: what the banner shows. */
export function unacknowledged(overview: AlertOverview | undefined): AlertView[] {
  return (overview?.open ?? []).filter((a) => !a.acknowledgedAt)
}

export function useAcknowledgeAlert() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrap(acknowledgeAdminAlert({ path: { alertId: id } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: alertKeys.all }),
  })
}

export function useAlertChannels() {
  return useQuery({
    queryKey: alertKeys.channels,
    queryFn: async () => unwrap(getAdminAlertChannels()),
  })
}

export function useUpdateAlertChannels() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: ChannelUpdate) => unwrap(updateAdminAlertChannels({ body })),
    onSuccess: (data) => queryClient.setQueryData(alertKeys.channels, data.settings),
  })
}

export function useTestAlertChannels() {
  return useMutation({ mutationFn: async () => unwrap(testAdminAlertChannels()) })
}
