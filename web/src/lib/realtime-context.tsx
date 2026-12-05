import { type QueryClient, type QueryKey, useQueryClient } from '@tanstack/react-query'
import { createContext, type ReactNode, useContext, useEffect, useRef, useState } from 'react'
import { alertKeys } from './api/adminAlerts'
import { commentKeys } from './api/comments'
import { unwrap } from './api/errors'
import { createRealtimeTicket } from './api/generated'
import { notificationKeys } from './api/notifications'
import { keys } from './api/queries'
import {
  type FieldConversionEvent,
  Realtime,
  type RealtimeMessage,
  type RealtimeState,
} from './realtime'

/**
 * Reads again what a change may have made stale. Invalidating alone is not
 * enough for a query whose first read is still under way: React Query would
 * hand back that read, which started before the change, and keep its answer
 * as current. Such a read is dropped first, so a new one starts, and
 * whoever waits on the old one gets the new one's answer.
 */
/** The record a comments.changed event is about, when it names one. */
function commentedRecord(payload: RealtimeMessage['payload']): string | undefined {
  return typeof payload?.recordId === 'string' ? payload.recordId : undefined
}

function refresh(queryClient: QueryClient, queryKey?: QueryKey) {
  // Only a query on screen is read again; a read nothing shows (a prefetch,
  // say) is left alone, since cancelling it would fail whoever awaits it.
  for (const query of queryClient.getQueryCache().findAll({ queryKey, type: 'active' })) {
    if (query.state.data === undefined && query.state.fetchStatus === 'fetching') {
      void query.cancel({ silent: true })
    }
  }
  void queryClient.invalidateQueries(queryKey ? { queryKey } : undefined)
}

interface PresenceUser {
  id: string
  name: string
}

interface RealtimeContextValue {
  client: Realtime | null
  state: RealtimeState
}

const RealtimeContext = createContext<RealtimeContextValue>({
  client: null,
  state: 'idle',
})

export function RealtimeProvider({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const queryClient = useQueryClient()
  const [client, setClient] = useState<Realtime | null>(null)
  const [state, setState] = useState<RealtimeState>('idle')

  // Create inside useEffect (not useMemo) so StrictMode's cleanup + remount
  // gets a fresh Realtime instance instead of reusing a stopped one.
  useEffect(() => {
    if (!enabled) {
      setClient(null)
      setState('idle')
      return
    }
    const instance = new Realtime({
      ticket: async () => {
        const res = await unwrap(createRealtimeTicket())
        return res.ticket
      },
      onStateChange: setState,
      onResync: () => {
        refresh(queryClient)
      },
    })
    setClient(instance)
    return () => {
      instance.stop()
      setClient(null)
    }
  }, [enabled, queryClient])

  return <RealtimeContext.Provider value={{ client, state }}>{children}</RealtimeContext.Provider>
}

export function useRealtimeState(): RealtimeState {
  return useContext(RealtimeContext).state
}

/** Follows a workspace so base list updates arrive live. */
export function useWorkspaceRealtime(workspaceId: string | undefined) {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()

  useEffect(() => {
    if (!client || !workspaceId) return
    return client.follow('workspace', workspaceId, (msg: RealtimeMessage) => {
      if (msg.type === 'subscribed' || (msg.type === 'event' && msg.name === 'workspace.changed')) {
        refresh(queryClient, keys.bases(workspaceId))
        // Members and roles change with the workspace: what the user may do
        // comes with the session.
        refresh(queryClient, keys.members(workspaceId))
        refresh(queryClient, keys.session)
      }
    })
  }, [client, workspaceId, queryClient])
}

/** Follows the signed-in user's own inbox, so new and read notifications show at once (and, for admins, the instance alerts). */
export function useInboxRealtime(userId: string | undefined) {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()

  useEffect(() => {
    if (!client || !userId) return
    return client.follow('user', userId, (msg: RealtimeMessage) => {
      if (msg.type === 'event' && msg.name === 'notifications.changed') {
        void queryClient.invalidateQueries({ queryKey: notificationKeys.all })
      }
      // M5-S05: the instance alerts changed (sent to instance admins only).
      if (msg.type === 'event' && msg.name === 'alerts.changed') {
        void queryClient.invalidateQueries({ queryKey: alertKeys.all })
      }
    })
  }, [client, userId, queryClient])
}

/** Follows table-list changes and refreshes the active table's linked calculations. */
export function useBaseRealtime(baseId: string | undefined, tableWithLinkedCalculations?: string) {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()

  useEffect(() => {
    if (!client || !baseId) return
    return client.follow('base', baseId, (msg: RealtimeMessage) => {
      if (msg.type === 'subscribed') {
        // Whatever changed before the server took the subscription was not
        // announced to this page, so what it read until now may be stale.
        refresh(queryClient, keys.tables(baseId))
        refresh(queryClient, keys.overview(baseId))
        refresh(queryClient, keys.search(baseId))
        if (tableWithLinkedCalculations) {
          invalidateTableRecords(queryClient, tableWithLinkedCalculations)
        }
        return
      }
      if (msg.type !== 'event') return
      if (msg.name === 'permissions.changed') {
        // Base roles or table and field rules changed: what this user may
        // see and do anywhere in the base may differ now.
        void queryClient.invalidateQueries()
      } else if (msg.name === 'base.changed') {
        refresh(queryClient, keys.tables(baseId))
        refresh(queryClient, keys.overview(baseId))
        refresh(queryClient, keys.search(baseId))
      } else if (
        msg.name === 'table.data.changed' &&
        tableWithLinkedCalculations &&
        msg.payload?.tableId &&
        msg.payload.tableId !== tableWithLinkedCalculations
      ) {
        // A lookup can read a calculation in a linked table, so its values
        // can change even when no record in that immediate table was edited.
        invalidateTableRecords(queryClient, tableWithLinkedCalculations)
      }
    })
  }, [client, baseId, queryClient, tableWithLinkedCalculations])
}

function invalidateTableRecords(queryClient: QueryClient, tableId: string) {
  refresh(queryClient, keys.records(tableId))
  refresh(queryClient, keys.recordDetails(tableId))
  refresh(queryClient, keys.groups(tableId))
  refresh(queryClient, keys.summaries(tableId))
}

/** Follows a table for live record/schema/view updates and returns active presence users. */
export function useTableRealtime(
  tableId: string | undefined,
  /** Told when a background field conversion of the table changes state. */
  onConversion?: (progress: NonNullable<FieldConversionEvent['progress']>) => void,
): PresenceUser[] {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()
  const [users, setUsers] = useState<PresenceUser[]>([])
  const onConversionRef = useRef(onConversion)
  onConversionRef.current = onConversion

  useEffect(() => {
    setUsers([])
    if (!client || !tableId) return
    return client.follow('table', tableId, (msg: RealtimeMessage) => {
      if (msg.type === 'presence' && Array.isArray(msg.users)) {
        setUsers(msg.users)
      } else if (msg.type === 'subscribed') {
        // Events reach this page only from here on: a change made between
        // reading the table and this answer was never announced to it.
        refresh(queryClient, ['search'])
        refresh(queryClient, keys.table(tableId))
        invalidateTableRecords(queryClient, tableId)
        refresh(queryClient, keys.links(tableId))
      } else if (msg.type === 'event' && msg.name === 'comments.changed') {
        // The event names the record; its comments and history are fetched
        // again, as the member sees them. Search does not cover comments.
        const recordId = commentedRecord(msg.payload)
        if (recordId) {
          refresh(queryClient, commentKeys.record(tableId, recordId))
          refresh(queryClient, [...keys.record(tableId, recordId), 'history'])
        } else {
          refresh(queryClient, commentKeys.table(tableId))
        }
      } else if (msg.type === 'event') {
        // A search of a base covers records, views and fields of every table,
        // so any change in this table may change what it finds.
        refresh(queryClient, ['search'])
        if (msg.name === 'field.conversion') {
          // Progress of a conversion that runs in the background: the fields
          // carry it, so read them again. The values change at the swap, which
          // announces schema.changed and records.changed itself.
          refresh(queryClient, keys.table(tableId))
          const progress = msg.payload?.progress
          if (progress && progress.state !== 'running') onConversionRef.current?.(progress)
        } else if (msg.name === 'records.changed') {
          invalidateTableRecords(queryClient, tableId)
          refresh(queryClient, keys.links(tableId))
        } else if (msg.name === 'schema.changed' || msg.name === 'views.changed') {
          refresh(queryClient, keys.table(tableId))
          if (msg.name === 'schema.changed') {
            invalidateTableRecords(queryClient, tableId)
            refresh(queryClient, keys.links(tableId))
          }
        }
      }
    })
  }, [client, tableId, queryClient])

  return users
}

/**
 * Follows the tables that link fields point at, so that a change to one of
 * their records reaches the cells that link to it: the record's name, and
 * whether a one-to-many link already claims it.
 */
export function useLinkedTablesRealtime(tableIds: readonly string[]) {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()
  const signature = tableIds.join('\n')

  // biome-ignore lint/correctness/useExhaustiveDependencies: the signature stands in for the ids
  useEffect(() => {
    if (!client || tableIds.length === 0) return
    const stops = tableIds.map((tableId) =>
      client.follow('table', tableId, (msg: RealtimeMessage) => {
        if (msg.type === 'subscribed') {
          // Changes made before the subscription took hold were not announced.
          refresh(queryClient, keys.links(tableId))
          refresh(queryClient, keys.table(tableId))
        } else if (msg.type !== 'event') {
          return
        } else if (msg.name === 'records.changed') {
          refresh(queryClient, keys.links(tableId))
        } else if (msg.name === 'schema.changed') {
          refresh(queryClient, keys.links(tableId))
          refresh(queryClient, keys.table(tableId))
        }
      }),
    )
    return () => {
      for (const stop of stops) stop()
    }
  }, [client, signature, queryClient])
}
