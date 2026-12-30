// M8-P20: the count of open suggestions of a base and hiding one.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import { countSuggestions, type HideRequest, hideSuggestion } from './generated'
import { healthKeys } from './tableHealth'

/** Under the key of the base's health, so that what changes one refreshes both. */
export function useSuggestionCount(baseId: string) {
  return useQuery({
    queryKey: [...healthKeys.base(baseId), 'suggestion-count'],
    queryFn: async () => unwrap(countSuggestions({ path: { baseId } })),
    staleTime: 60_000,
  })
}

export function useHideSuggestion(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ tableId, ...body }: HideRequest & { tableId: string }) =>
      unwrap(hideSuggestion({ path: { baseId, tableId }, body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: healthKeys.base(baseId) }),
  })
}
