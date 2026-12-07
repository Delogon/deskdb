// The time zone a workspace's days begin and end in: the default of charts and
// bucketed aggregates that name none (docs/OPERATIONS.md, "Time zones").
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import { updateWorkspaceTimeZone } from './generated'
import { keys } from './queries'

/** Saves the zone, then refreshes the session, which carries it for every page. */
export function useUpdateWorkspaceTimeZone(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (timeZone: string) =>
      unwrap(
        updateWorkspaceTimeZone({ path: { workspaceId: workspaceId ?? '' }, body: { timeZone } }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.session }),
  })
}
