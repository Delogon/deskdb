// The setup scorecard of the admin panel (#88).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  getAdminScorecard,
  type ScorecardReport,
  type ScorecardRow,
  type ScorecardSettings,
  updateAdminScorecardSettings,
} from './generated'

export type { ScorecardReport, ScorecardRow, ScorecardSettings }

export function useAdminScorecard() {
  return useQuery({
    queryKey: ['admin', 'scorecard'],
    queryFn: async () => unwrap(getAdminScorecard()),
    refetchInterval: 60_000,
  })
}

/** Confirms the secret key backup or turns the update check on or off. */
export function useUpdateScorecardSettings() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: ScorecardSettings) => unwrap(updateAdminScorecardSettings({ body })),
    onSuccess: (data) => queryClient.setQueryData(['admin', 'scorecard'], data),
  })
}
