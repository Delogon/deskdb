// The disk-full guard (M5-S08): the volumes, the ballast, and releasing it.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type BallastRelease,
  type BallastStatus,
  type DiskStatus,
  getAdminDisk,
  releaseAdminBallast,
  type VolumeStatus,
} from './generated'

export type { BallastRelease, BallastStatus, DiskStatus, VolumeStatus }

const diskKey = ['admin', 'disk'] as const

export function useAdminDisk() {
  return useQuery({
    queryKey: diskKey,
    queryFn: async () => unwrap(getAdminDisk()),
    refetchInterval: 15_000,
  })
}

/** Deletes the ballast file. An explicit admin action; the server audits it. */
export function useReleaseBallast() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(releaseAdminBallast()),
    onSuccess: (result) => {
      queryClient.setQueryData(diskKey, result.status)
      void queryClient.invalidateQueries({ queryKey: ['admin', 'alerts'] })
    },
  })
}
