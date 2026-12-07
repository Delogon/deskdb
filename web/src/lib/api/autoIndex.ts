// Automatic indexes of one base (M7-D02): the base's own switch, or the
// instance's.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import { type AutoIndexState, getBaseAutoIndex, setBaseAutoIndex } from './generated'

export type { AutoIndexState }

const key = (baseId: string) => ['auto-index', baseId] as const

export function useAutoIndex(baseId: string) {
  return useQuery({
    queryKey: key(baseId),
    queryFn: async () => unwrap(getBaseAutoIndex({ path: { baseId } })),
  })
}

/** true or false for this base, null to follow the instance. */
export function useSetAutoIndex(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (enabled: boolean | null) =>
      unwrap(setBaseAutoIndex({ path: { baseId }, body: { enabled } })),
    onSuccess: (data) => queryClient.setQueryData(key(baseId), data),
  })
}
