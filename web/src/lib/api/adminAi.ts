// The AI provider section of the admin panel (M6-A05).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AiSettings,
  type AiSettingsUpdate,
  type AiTestResult,
  getAdminAi,
  testAdminAi,
  updateAdminAi,
} from './generated'

export type { AiSettings, AiSettingsUpdate, AiTestResult }

export function useAdminAi() {
  return useQuery({ queryKey: ['admin', 'ai'], queryFn: async () => unwrap(getAdminAi()) })
}

export function useUpdateAdminAi() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: AiSettingsUpdate) => unwrap(updateAdminAi({ body })),
    onSuccess: (data) => queryClient.setQueryData(['admin', 'ai'], data),
  })
}

export function useTestAdminAi() {
  return useMutation({ mutationFn: async () => unwrap(testAdminAi()) })
}
