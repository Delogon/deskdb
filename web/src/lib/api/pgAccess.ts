// Read connections to a base, app databases and the endpoint's CA certificate
// (docs/POSTGRES.md). A password in an answer is never put into the query
// cache: the mutations keep it only as long as the screen that shows it.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, unwrap, unwrapEmpty } from './errors'
import {
  type AppDatabase,
  type AppDatabaseCreate,
  type AppDatabaseUpdate,
  createAppDatabase,
  createPgConnection,
  describePgConnection,
  disableAppDatabase,
  dropAppDatabase,
  getPostgresCa,
  listAppDatabaseBackups,
  listAppDatabases,
  listPgConnections,
  type PgConnection,
  type PgConnectionCreate,
  restoreAppDatabase,
  restoreAppDatabaseBackup,
  revokePgConnection,
  rotateAppDatabasePassword,
  rotatePgConnection,
  startAppDatabaseEmpty,
  updateAppDatabase,
} from './generated'

export type {
  AppDatabase,
  AppDatabaseArchive,
  AppDatabaseList,
  PgConnection,
  PgConnectionLayout,
  PgConnections,
  PostgresEndpoint,
} from './generated'

/** How often a list is asked again while something in it is still changing. */
export const POLL_MS = 2000

const connectionsKey = (baseId: string) => ['pg-connections', baseId] as const
const appKey = ['admin', 'app-databases'] as const

/** Whether the server is still working on a connection. */
export function isSettling(c: PgConnection): boolean {
  return c.state === 'pending' || c.state === 'dropping' || Boolean(c.updating)
}

export function usePgConnections(baseId: string) {
  return useQuery({
    queryKey: connectionsKey(baseId),
    queryFn: async () => unwrap(listPgConnections({ path: { baseId } })),
    refetchInterval: (q) => (q.state.data?.connections?.some(isSettling) ? POLL_MS : false),
  })
}

export function usePgLayout(id: string, updating: boolean) {
  return useQuery({
    queryKey: ['pg-connection-layout', id, updating],
    queryFn: async () => unwrap(describePgConnection({ path: { id } })),
  })
}

export function useCreatePgConnection(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: PgConnectionCreate) =>
      unwrap(createPgConnection({ path: { baseId }, body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: connectionsKey(baseId) }),
  })
}

export function useRotatePgConnection(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    gcTime: 0,
    mutationFn: async (id: string) => unwrap(rotatePgConnection({ path: { id } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: connectionsKey(baseId) }),
  })
}

export function useRevokePgConnection(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrapEmpty(revokePgConnection({ path: { id } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: connectionsKey(baseId) }),
  })
}

/** The CA certificate as PEM text, or null when DeskDB offers none. */
export function usePostgresCa() {
  return useQuery({
    queryKey: ['postgres-ca'],
    queryFn: async () => {
      try {
        return (await unwrap(getPostgresCa({ parseAs: 'text' }))) as unknown as string
      } catch (error) {
        if (error instanceof ApiError && error.notFound) return null
        throw error
      }
    },
  })
}

export function useAppDatabases() {
  return useQuery({
    queryKey: appKey,
    queryFn: async () => unwrap(listAppDatabases()),
    refetchInterval: (q) =>
      q.state.data?.databases.some(
        (d) => d.state === 'pending' || d.state === 'dropping' || isRestoring(d),
      )
        ? POLL_MS
        : false,
  })
}

/** Whether a restore from a backup is waiting or running. */
export function isRestoring(d: AppDatabase): boolean {
  return d.restoreState === 'queued' || d.restoreState === 'running'
}

/** The stored backups that hold the app database `name` (without app_). */
export function useAppDatabaseBackups(name: string) {
  return useQuery({
    queryKey: ['admin', 'app-database-backups', name],
    queryFn: async () => unwrap(listAppDatabaseBackups({ query: { name } })),
  })
}

export function useCreateAppDatabase() {
  const queryClient = useQueryClient()
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: AppDatabaseCreate) => unwrap(createAppDatabase({ body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKey }),
  })
}

export function useRotateAppDatabase() {
  const queryClient = useQueryClient()
  return useMutation({
    gcTime: 0,
    mutationFn: async (databaseId: string) =>
      unwrap(rotateAppDatabasePassword({ path: { databaseId } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKey }),
  })
}

export type AppDatabaseChange =
  | { kind: 'update'; id: string; body: AppDatabaseUpdate }
  | { kind: 'disable' | 'restore'; id: string }
  | { kind: 'drop'; id: string; confirmDatabase: string; skipBackup?: boolean }
  | { kind: 'restoreBackup'; id: string; backupId: string; confirmDatabase: string }
  | { kind: 'startEmpty'; id: string; confirmDatabase: string }

export function useChangeAppDatabase() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: AppDatabaseChange) => {
      const path = { databaseId: change.id }
      switch (change.kind) {
        case 'update':
          return unwrap(updateAppDatabase({ path, body: change.body }))
        case 'disable':
          return unwrap(disableAppDatabase({ path }))
        case 'restore':
          return unwrap(restoreAppDatabase({ path }))
        case 'drop':
          return unwrap(
            dropAppDatabase({
              path,
              body: {
                confirmDatabase: change.confirmDatabase,
                skipBackup: change.skipBackup,
              },
            }),
          )
        case 'restoreBackup':
          return unwrap(
            restoreAppDatabaseBackup({
              path,
              body: { backupId: change.backupId, confirmDatabase: change.confirmDatabase },
            }),
          )
        case 'startEmpty':
          return unwrap(
            startAppDatabaseEmpty({ path, body: { confirmDatabase: change.confirmDatabase } }),
          )
      }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKey }),
  })
}
