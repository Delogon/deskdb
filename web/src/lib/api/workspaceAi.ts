// M6-A21: AI in one workspace, as an owner switches it: on or off, its own
// budget, and whether personal data may go to the AI provider.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  getWorkspaceAi,
  updateWorkspaceAi,
  type WorkspaceAiState,
  type WorkspaceAiUpdate,
} from './generated'

export type { WorkspaceAiState, WorkspaceAiUpdate }

const key = (workspaceId: string) => ['workspace-ai', workspaceId] as const

/** Where AI stands in the workspace: the provider's host, the budget, the switches. */
export function useWorkspaceAi(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: key(workspaceId ?? ''),
    enabled: enabled && Boolean(workspaceId),
    queryFn: async () => unwrap(getWorkspaceAi({ path: { workspaceId: workspaceId ?? '' } })),
  })
}

/** Saves the form. The server answers with the new state. */
export function useUpdateWorkspaceAi(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: WorkspaceAiUpdate) =>
      unwrap(updateWorkspaceAi({ path: { workspaceId: workspaceId ?? '' }, body })),
    onSuccess: (state) => queryClient.setQueryData(key(workspaceId ?? ''), state),
  })
}
