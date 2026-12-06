// The Encryption section (M5-S15): which key exchange each outbound
// connection last negotiated, and the require-hybrid switch per class.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type EncryptionClass,
  type EncryptionDestination,
  type EncryptionStatus,
  getAdminEncryption,
  setAdminEncryptionPolicy,
} from './generated'

export type { EncryptionClass, EncryptionDestination, EncryptionStatus }

const key = ['admin', 'encryption'] as const

export function useAdminEncryption() {
  return useQuery({
    queryKey: key,
    queryFn: async () => unwrap(getAdminEncryption()),
    refetchInterval: 30_000,
  })
}

/** Turns "require a hybrid key exchange" on or off for one class of destination. */
export function useSetEncryptionPolicy() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (v: { class: string; requireHybrid: boolean }) =>
      unwrap(setAdminEncryptionPolicy({ body: v })),
    onSuccess: (status) => {
      queryClient.setQueryData(key, status)
      void queryClient.invalidateQueries({ queryKey: ['admin', 'scorecard'] })
    },
  })
}
