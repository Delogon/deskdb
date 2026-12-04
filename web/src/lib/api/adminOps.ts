// The operations half of the admin API (#86): log levels, jobs, e-mail
// settings, storage and system information.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  discardAdminJob,
  type EmailSettings,
  type EmailUpdate,
  getAdminEmail,
  getAdminLogLevels,
  getAdminStorage,
  getAdminSystem,
  type JobsOverview,
  type LogLevelState,
  listAdminJobs,
  retryAdminJob,
  type StorageReport,
  type SystemInfo,
  sendAdminTestEmail,
  setAdminLogLevels,
  updateAdminEmail,
} from './generated'

export type { EmailSettings, EmailUpdate, JobsOverview, LogLevelState, StorageReport, SystemInfo }

export const JOBS_PAGE_SIZE = 25

export function useAdminJobs(state: 'failed' | 'dead' | '', offset: number) {
  return useQuery({
    queryKey: ['admin', 'jobs', state, offset],
    queryFn: async () =>
      unwrap(
        listAdminJobs({ query: { state: state || undefined, limit: JOBS_PAGE_SIZE, offset } }),
      ),
    placeholderData: (previous) => previous,
    refetchInterval: 15_000,
  })
}

/** Retries or discards one failed or dead job. */
export function useJobAction() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (action: { kind: 'retry' | 'discard'; id: string }): Promise<void> => {
      const path = { jobId: action.id }
      if (action.kind === 'retry') await unwrap(retryAdminJob({ path }))
      else await unwrap(discardAdminJob({ path }))
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['admin', 'jobs'] }),
  })
}

export function useAdminEmail() {
  return useQuery({ queryKey: ['admin', 'email'], queryFn: async () => unwrap(getAdminEmail()) })
}

export function useUpdateAdminEmail() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: EmailUpdate) => unwrap(updateAdminEmail({ body })),
    onSuccess: (data) => queryClient.setQueryData(['admin', 'email'], data),
  })
}

export function useSendTestEmail() {
  return useMutation({
    mutationFn: async (body: { to: string; lang?: string }) => unwrap(sendAdminTestEmail({ body })),
  })
}

export function useAdminStorage() {
  return useQuery({
    queryKey: ['admin', 'storage'],
    queryFn: async () => unwrap(getAdminStorage()),
  })
}

export function useAdminSystem() {
  return useQuery({ queryKey: ['admin', 'system'], queryFn: async () => unwrap(getAdminSystem()) })
}

export function useLogLevels() {
  return useQuery({
    queryKey: ['admin', 'logLevels'],
    queryFn: async () => unwrap(getAdminLogLevels()),
  })
}

export function useSetLogLevels() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: {
      global?: LogLevelState['global']
      modules?: Record<string, string>
    }) => unwrap(setAdminLogLevels({ body })),
    onSuccess: (data) => queryClient.setQueryData(['admin', 'logLevels'], data),
  })
}
