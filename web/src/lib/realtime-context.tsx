import { useQueryClient } from '@tanstack/react-query'
import { createContext, type ReactNode, useContext, useEffect, useState } from 'react'
import { unwrap } from './api/errors'
import { createRealtimeTicket } from './api/generated'
import { keys } from './api/queries'
import { Realtime, type RealtimeMessage, type RealtimeState } from './realtime'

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
        void queryClient.invalidateQueries()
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
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
        // Members and roles change with the workspace: what the user may do
        // comes with the session.
        void queryClient.invalidateQueries({ queryKey: keys.members(workspaceId) })
        void queryClient.invalidateQueries({ queryKey: keys.session })
      }
    })
  }, [client, workspaceId, queryClient])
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
        void queryClient.invalidateQueries({ queryKey: keys.tables(baseId) })
        void queryClient.invalidateQueries({ queryKey: keys.overview(baseId) })
        void queryClient.invalidateQueries({ queryKey: keys.search(baseId) })
        if (tableWithLinkedCalculations) {
          invalidateTableRecords(queryClient, tableWithLinkedCalculations)
        }
        return
      }
      if (msg.type !== 'event') return
      if (msg.name === 'base.changed') {
        void queryClient.invalidateQueries({ queryKey: keys.tables(baseId) })
        void queryClient.invalidateQueries({ queryKey: keys.overview(baseId) })
        void queryClient.invalidateQueries({ queryKey: keys.search(baseId) })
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

function invalidateTableRecords(queryClient: ReturnType<typeof useQueryClient>, tableId: string) {
  void queryClient.invalidateQueries({ queryKey: keys.records(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.recordDetails(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.groups(tableId) })
  void queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) })
}

/** Follows a table for live record/schema/view updates and returns active presence users. */
export function useTableRealtime(tableId: string | undefined): PresenceUser[] {
  const { client } = useContext(RealtimeContext)
  const queryClient = useQueryClient()
  const [users, setUsers] = useState<PresenceUser[]>([])

  useEffect(() => {
    setUsers([])
    if (!client || !tableId) return
    return client.follow('table', tableId, (msg: RealtimeMessage) => {
      if (msg.type === 'presence' && Array.isArray(msg.users)) {
        setUsers(msg.users)
      } else if (msg.type === 'subscribed') {
        // Events reach this page only from here on: a change made between
        // reading the table and this answer was never announced to it.
        void queryClient.invalidateQueries({ queryKey: ['search'] })
        void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
        invalidateTableRecords(queryClient, tableId)
        void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
      } else if (msg.type === 'event') {
        // A search of a base covers records, views and fields of every table,
        // so any change in this table may change what it finds.
        void queryClient.invalidateQueries({ queryKey: ['search'] })
        if (msg.name === 'records.changed') {
          invalidateTableRecords(queryClient, tableId)
          void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
        } else if (msg.name === 'schema.changed' || msg.name === 'views.changed') {
          void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
          if (msg.name === 'schema.changed') {
            invalidateTableRecords(queryClient, tableId)
            void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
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
          void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
          void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
        } else if (msg.type !== 'event') {
          return
        } else if (msg.name === 'records.changed') {
          void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
        } else if (msg.name === 'schema.changed') {
          void queryClient.invalidateQueries({ queryKey: keys.links(tableId) })
          void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
        }
      }),
    )
    return () => {
      for (const stop of stops) stop()
    }
  }, [client, signature, queryClient])
}
