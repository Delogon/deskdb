// Read-only SQL for agents: the switch of a base (M6-A15, docs/SQL.md).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import { getBaseSqlAccess, updateBaseSqlAccess } from './generated'

export const sqlAccessKey = (baseId: string) => ['sql-access', baseId] as const

/** Whether the base is open to SQL, and whether the instance offers SQL at all. */
export function useSqlAccess(baseId: string, enabled = true) {
  return useQuery({
    queryKey: sqlAccessKey(baseId),
    enabled: enabled && Boolean(baseId),
    queryFn: async () => unwrap(getBaseSqlAccess({ path: { baseId } })),
  })
}

/** Opens the base to SQL, or closes it. Workspace owners only. */
export function useSetSqlAccess(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (enabled: boolean) =>
      unwrap(updateBaseSqlAccess({ path: { baseId }, body: { enabled } })),
    onSuccess: (data) => queryClient.setQueryData(sqlAccessKey(baseId), data),
  })
}

/** Includes personal data in the SQL views of the base, or leaves it out (M6-A21). */
export function useSetSqlPersonalData(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ enabled, personalData }: { enabled: boolean; personalData: boolean }) =>
      unwrap(updateBaseSqlAccess({ path: { baseId }, body: { enabled, personalData } })),
    onSuccess: (data) => queryClient.setQueryData(sqlAccessKey(baseId), data),
  })
}
