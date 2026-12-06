// PostgreSQL extensions (M7-D06): the state of pgvector and the SQL line for a database administrator.
import { useQuery } from '@tanstack/react-query'
import { unwrap } from './errors'
import { type ExtensionAttempt, type ExtensionInfo, getAdminExtensions } from './generated'

export type { ExtensionAttempt, ExtensionInfo }

/** Opening the page reads the catalogue again on the server, so a fix shows at once. */
export function useAdminExtensions() {
  return useQuery({
    queryKey: ['admin', 'extensions'] as const,
    queryFn: async () => (await unwrap(getAdminExtensions())).extensions ?? [],
    refetchInterval: 30_000,
  })
}
