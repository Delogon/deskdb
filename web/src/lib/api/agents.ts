// M6-A09: what the "Connect an AI agent" dialog and the admin section
// "AI and agents" read and change besides tokens and settings.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AgentStatus,
  type AgentToken,
  getAgentStatus,
  listAdminAgentTokens,
  revokeAdminAgentToken,
} from './generated'

export type { AgentStatus, AgentToken }

const keys = {
  status: ['agents', 'status'] as const,
  tokens: ['admin', 'agent-tokens'] as const,
}

/** Whether AI agents may connect to this instance. */
export function useAgentStatus(enabled = true) {
  return useQuery({
    queryKey: keys.status,
    queryFn: async () => unwrap(getAgentStatus()),
    enabled,
  })
}

/** Forget what was read about the switch, after an admin changed it. */
export function useRefreshAgentStatus() {
  const queryClient = useQueryClient()
  return () => void queryClient.invalidateQueries({ queryKey: keys.status })
}

/** The tokens used through MCP in the last 30 days (instance admins only). */
export function useAgentTokens() {
  return useQuery({
    queryKey: keys.tokens,
    queryFn: async () => (await unwrap(listAdminAgentTokens())).items ?? [],
  })
}

/** Revokes one of them. */
export function useRevokeAgentToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (tokenId: string) => unwrap(revokeAdminAgentToken({ path: { tokenId } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.tokens }),
  })
}
