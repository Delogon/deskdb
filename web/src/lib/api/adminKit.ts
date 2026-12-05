// The recovery kit (M5-S03): status, showing it until it is confirmed, and
// confirming it with the check code.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  confirmAdminRecoveryKit,
  getAdminRecoveryKit,
  type KitMaterial,
  type KitStatus,
  showAdminRecoveryKit,
} from './generated'

export type { KitMaterial, KitStatus }

const statusKey = ['admin', 'recovery-kit'] as const

export function useRecoveryKitStatus() {
  return useQuery({ queryKey: statusKey, queryFn: async () => unwrap(getAdminRecoveryKit()) })
}

/** Shows the kit with its keys. The server audits each call and refuses once the kit is confirmed. */
export function useShowRecoveryKit() {
  return useMutation({ mutationFn: async () => unwrap(showAdminRecoveryKit()) })
}

export function useConfirmRecoveryKit() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (checkCode: string) =>
      unwrap(confirmAdminRecoveryKit({ body: { checkCode } })),
    onSuccess: (status) => {
      queryClient.setQueryData(statusKey, status)
      void queryClient.invalidateQueries({ queryKey: ['admin', 'scorecard'] })
    },
  })
}
