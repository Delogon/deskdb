import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { downloadTemplate } from '../transfer'
import { unwrap, unwrapEmpty } from './errors'
import {
  type ApiTokenCreate,
  type Base,
  type BasePermissions,
  type BaseRoleRequest,
  createApiToken,
  createBase,
  getBase,
  getBasePermissions,
  type ImportBaseRequest,
  importBaseTemplate,
  leaveWorkspace,
  listApiTokens,
  listBases,
  listTrash,
  listWorkspaceMembers,
  purgeFromTrash,
  removeWorkspaceMember,
  restoreFromTrash,
  revokeApiToken,
  setBaseRole,
  setTablePermissions,
  type TableAccessRequest,
  trashBase,
  updateBase,
  updateWorkspaceMember,
  type WorkspaceMember,
} from './generated'
import { invalidateTableData, keys } from './keys'

export function useBases(workspaceId: string | undefined) {
  return useQuery({
    queryKey: keys.bases(workspaceId ?? ''),
    queryFn: async () => unwrap(listBases({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined,
  })
}

/** One base, with the workspace it belongs to. */
export function useBase(baseId: string | undefined) {
  return useQuery({
    queryKey: ['base', baseId ?? ''],
    queryFn: async () => unwrap(getBase({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined,
    staleTime: 60_000,
  })
}

export function useCreateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { name: string; icon?: string; color?: string; template?: string }) =>
      unwrap(createBase({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) =>
      queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) }),
  })
}

/** Imports a template document as a new base. The request names the records it stores. */
export function useImportBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: ImportBaseRequest) =>
      unwrap(importBaseTemplate({ path: { workspaceId: workspaceId ?? '' }, body: input })),
    onSuccess: (base: Base) => {
      void queryClient.invalidateQueries({ queryKey: keys.bases(base.workspaceId) })
      void queryClient.invalidateQueries({ queryKey: keys.trash(base.workspaceId) })
    },
  })
}

/**
 * Stores a base as a template file: its tables, fields and shared views,
 * and with includeRecords what the tables hold.
 */
export function useExportTemplate() {
  return useMutation({
    mutationFn: async (input: { baseId: string; includeRecords: boolean }) =>
      downloadTemplate(input.baseId, input.includeRecords),
  })
}

export function useUpdateBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { baseId: string; name?: string; icon?: string; color?: string }) => {
      const { baseId, ...body } = input
      return unwrap(updateBase({ path: { baseId }, body }))
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
      }
    },
  })
}

export function useTrashBase(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (baseId: string) => {
      await unwrapEmpty(trashBase({ path: { baseId } }))
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
      }
    },
  })
}

export function useTrash(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.trash(workspaceId ?? ''),
    queryFn: async () => unwrap(listTrash({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined && enabled,
  })
}

export function useWorkspaceMembers(workspaceId: string | undefined) {
  return useQuery({
    queryKey: keys.members(workspaceId ?? ''),
    queryFn: async () => unwrap(listWorkspaceMembers({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: workspaceId !== undefined,
    staleTime: 60_000,
  })
}

export type MemberChange =
  | { kind: 'role'; userId: string; role: WorkspaceMember['role'] }
  | { kind: 'remove'; userId: string }
  | { kind: 'leave' }

/** Changes a member's role, removes a member, or leaves the workspace. */
export function useManageMembers(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: MemberChange) => {
      const path = { workspaceId: workspaceId ?? '' }
      switch (change.kind) {
        case 'role':
          return unwrap(
            updateWorkspaceMember({
              path: { ...path, userId: change.userId },
              body: { role: change.role },
            }),
          )
        case 'remove':
          return unwrap(removeWorkspaceMember({ path: { ...path, userId: change.userId } }))
        case 'leave':
          return unwrap(leaveWorkspace({ path }))
      }
    },
    onSettled: () => {
      // A change of one's own role changes what the session allows.
      void queryClient.invalidateQueries({ queryKey: keys.members(workspaceId ?? '') })
      void queryClient.invalidateQueries({ queryKey: keys.session })
    },
  })
}

/** The base roles and table and field rules of a base, for owners and admins. */
export function useBasePermissions(baseId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.permissions(baseId ?? ''),
    queryFn: async () => unwrap(getBasePermissions({ path: { baseId: baseId ?? '' } })),
    enabled: baseId !== undefined && enabled,
  })
}

export type PermissionChange =
  | { kind: 'baseRole'; userId: string; role: BaseRoleRequest['role'] }
  | { kind: 'table'; tableId: string; body: TableAccessRequest }

/**
 * Sets a member's role in a base or replaces the rules of a table. What the
 * signed-in user sees of the base may change with it, so everything is
 * loaded again.
 */
export function useChangePermissions(baseId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: PermissionChange): Promise<BasePermissions> => {
      switch (change.kind) {
        case 'baseRole':
          return unwrap(
            setBaseRole({
              path: { baseId: baseId ?? '', userId: change.userId },
              body: { role: change.role },
            }),
          )
        case 'table':
          return unwrap(
            setTablePermissions({ path: { tableId: change.tableId }, body: change.body }),
          )
      }
    },
    onSuccess: (permissions) => {
      queryClient.setQueryData(keys.permissions(baseId ?? ''), permissions)
    },
    onSettled: () => {
      void queryClient.invalidateQueries()
    },
  })
}

/** The signed-in user's personal access tokens. */
export function useApiTokens(enabled: boolean) {
  return useQuery({
    queryKey: keys.tokens,
    queryFn: async () => unwrap(listApiTokens()),
    enabled,
  })
}

/** Creates a personal access token. The answer holds its secret, shown once. */
export function useCreateApiToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: ApiTokenCreate) => unwrap(createApiToken({ body })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.tokens }),
  })
}

/** Revokes a personal access token. */
export function useRevokeApiToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (tokenId: string) => unwrap(revokeApiToken({ path: { tokenId } })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: keys.tokens }),
  })
}

export function useRestoreTrash(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (trashId: string) => unwrap(restoreFromTrash({ path: { trashId } })),
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
        void queryClient.invalidateQueries({ queryKey: keys.bases(workspaceId) })
      }
      void queryClient.invalidateQueries({ queryKey: ['tables'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      void queryClient.invalidateQueries({ queryKey: ['table'] })
      void invalidateTableData(queryClient)
    },
  })
}

export function usePurgeTrash(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (trashId: string) => {
      await unwrapEmpty(purgeFromTrash({ path: { trashId } }))
    },
    onSuccess: () => {
      if (workspaceId) {
        void queryClient.invalidateQueries({ queryKey: keys.trash(workspaceId) })
      }
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
    },
  })
}
