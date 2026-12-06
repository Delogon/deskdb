// M6-A14: the OAuth consent screen, the connected apps of a person and the
// admin panel for clients. The server side is the contract of
// internal/oauth/contract.go.
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AdminClient,
  type ApproveBody,
  approveOAuthRequest,
  type Connection,
  denyOAuthRequest,
  endOAuthConnection,
  getOAuthRequest,
  listAdminOAuthClients,
  listBases,
  listOAuthConnections,
  type AuthorizationRequest as OAuthRequest,
  removeAdminOAuthClient,
} from './generated'

export type { AdminClient, ApproveBody, Connection, OAuthRequest }

const keys = {
  request: (id: string) => ['oauth', 'request', id] as const,
  connections: ['oauth', 'connections'] as const,
  clients: ['admin', 'oauth-clients'] as const,
  bases: (workspaceId: string) => ['oauth', 'bases', workspaceId] as const,
}

/** The pending request the consent screen shows. It is read once and never retried. */
export function useOAuthRequest(id: string) {
  return useQuery({
    queryKey: keys.request(id),
    queryFn: async () => unwrap(getOAuthRequest({ path: { requestId: id } })),
    retry: false,
    staleTime: Infinity,
  })
}

/** Approves a request; the answer is the address the browser goes to next. */
export function useApproveOAuthRequest(id: string) {
  const queryClient = useQueryClient()
  return useMutation({
    // The contract's approve input embeds its path parameter in an unexported
    // struct, so the generated type leaves `path` out; the address needs it.
    mutationFn: async (body: ApproveBody) =>
      unwrap(approveOAuthRequest({ path: { requestId: id }, body })),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: keys.connections }),
  })
}

/** Denies a request; the answer is the address the browser goes to next. */
export function useDenyOAuthRequest(id: string) {
  return useMutation({
    mutationFn: async () => unwrap(denyOAuthRequest({ path: { requestId: id } })),
  })
}

/** The bases of the person's workspaces, one list per workspace, for the base choice. */
export function useBasesOfWorkspaces(workspaceIds: readonly string[]) {
  return useQueries({
    queries: workspaceIds.map((workspaceId) => ({
      queryKey: keys.bases(workspaceId),
      queryFn: async () => unwrap(listBases({ path: { workspaceId } })),
    })),
  })
}

/** The person's connected apps. */
export function useOAuthConnections(enabled = true) {
  return useQuery({
    queryKey: keys.connections,
    enabled,
    queryFn: async () => (await unwrap(listOAuthConnections())).connections ?? [],
  })
}

/** Disconnects one app and revokes its tokens. */
export function useEndOAuthConnection() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrap(endOAuthConnection({ path: { connectionId: id } })),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: keys.connections })
      void queryClient.invalidateQueries({ queryKey: ['api-tokens'] })
    },
  })
}

/** Every registered client with its number of connections (instance admins). */
export function useAdminOAuthClients() {
  return useQuery({
    queryKey: keys.clients,
    queryFn: async () => (await unwrap(listAdminOAuthClients())).clients ?? [],
  })
}

/** Removes and blocks a client; every connection of it ends. */
export function useRemoveAdminOAuthClient() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrap(removeAdminOAuthClient({ path: { clientId: id } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.clients }),
  })
}
