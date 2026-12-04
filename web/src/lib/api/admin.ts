// The instance admin API behind the admin panel (web/src/pages/admin), and
// the public sign-up and password-reset calls that go with it.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  getRegistration,
  type InstanceSetting,
  listAdminSettings,
  listAdminUsers,
  listAdminWorkspaces,
  type QuotaOverride,
  resetAdminUserFactors,
  resetPassword,
  sendAdminUserPasswordReset,
  setAdminWorkspaceQuota,
  signUp,
  type UserEntry,
  type UserList,
  updateAdminSettings,
  updateAdminUser,
  verifySignUp,
  type WorkspaceEntry,
  type WorkspaceList,
} from './generated'

export type { InstanceSetting, QuotaOverride, UserEntry, UserList, WorkspaceEntry, WorkspaceList }

const adminKeys = {
  settings: ['admin', 'settings'] as const,
  users: (search: string, offset: number) => ['admin', 'users', search, offset] as const,
  workspaces: (search: string, offset: number) => ['admin', 'workspaces', search, offset] as const,
}

/** The page size of the user and workspace lists. */
export const ADMIN_PAGE_SIZE = 25

/** The instance settings with their values, and which the environment locks. */
export function useAdminSettings() {
  return useQuery({
    queryKey: adminKeys.settings,
    queryFn: async () => (await unwrap(listAdminSettings())).items ?? [],
  })
}

/** Changes settings; the answer replaces the cached list. */
export function useUpdateAdminSettings() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (values: Record<string, unknown>) =>
      (await unwrap(updateAdminSettings({ body: { values } }))).items ?? [],
    onSuccess: (items) => {
      queryClient.setQueryData(adminKeys.settings, items)
      void queryClient.invalidateQueries({ queryKey: ['admin', 'workspaces'] })
    },
  })
}

/** Looks up one setting's effective value by key. */
export function settingValue<T>(
  items: readonly InstanceSetting[] | undefined,
  key: string,
): T | undefined {
  return items?.find((s) => s.key === key)?.value as T | undefined
}

export function useAdminUsers(search: string, offset: number) {
  return useQuery({
    queryKey: adminKeys.users(search, offset),
    queryFn: async () =>
      unwrap(
        listAdminUsers({ query: { search: search || undefined, limit: ADMIN_PAGE_SIZE, offset } }),
      ),
    placeholderData: (previous) => previous,
  })
}

export type UserAction =
  | { kind: 'grantAdmin' | 'revokeAdmin' | 'disable' | 'enable'; id: string }
  | { kind: 'resetFactors'; id: string }
  | { kind: 'sendPasswordReset'; id: string; lang: string }

/** Changes one account: admin, disabled, second factors or a password-reset mail. */
export function useUserAction() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (action: UserAction): Promise<void> => {
      const path = { userId: action.id }
      switch (action.kind) {
        case 'grantAdmin':
          await unwrap(updateAdminUser({ path, body: { isAdmin: true } }))
          return
        case 'revokeAdmin':
          await unwrap(updateAdminUser({ path, body: { isAdmin: false } }))
          return
        case 'disable':
          await unwrap(updateAdminUser({ path, body: { disabled: true } }))
          return
        case 'enable':
          await unwrap(updateAdminUser({ path, body: { disabled: false } }))
          return
        case 'resetFactors':
          await unwrap(resetAdminUserFactors({ path }))
          return
        case 'sendPasswordReset':
          await unwrap(sendAdminUserPasswordReset({ path, body: { lang: action.lang } }))
      }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['admin', 'users'] }),
  })
}

export function useAdminWorkspaces(search: string, offset: number) {
  return useQuery({
    queryKey: adminKeys.workspaces(search, offset),
    queryFn: async () =>
      unwrap(
        listAdminWorkspaces({
          query: { search: search || undefined, limit: ADMIN_PAGE_SIZE, offset },
        }),
      ),
    placeholderData: (previous) => previous,
  })
}

/** Replaces a workspace's own limits. */
export function useSetWorkspaceQuota() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { workspaceId: string; limits: QuotaOverride }) =>
      unwrap(
        setAdminWorkspaceQuota({ path: { workspaceId: input.workspaceId }, body: input.limits }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['admin', 'workspaces'] }),
  })
}

/** Whether people may open an account without an invitation. Public. */
export function useRegistration() {
  return useQuery({
    queryKey: ['registration'],
    queryFn: async () => unwrap(getRegistration()),
    staleTime: 60_000,
  })
}

/**
 * Asks for an account with a password while registration is open. Nothing is
 * created yet: a link is mailed to the address, and the account exists after
 * the link is used (useVerifySignUp).
 */
export function useSignUp() {
  return useMutation({
    mutationFn: async (body: { email: string; name: string; password: string; lang?: string }) =>
      unwrap(signUp({ body })),
  })
}

/** Opens the account of a sign-up with the token of the link mailed to its address. */
export function useVerifySignUp() {
  return useMutation({
    mutationFn: async (token: string) => {
      await unwrap(verifySignUp({ body: { token } }))
    },
  })
}

/** Chooses a new password with the token of a reset link. */
export function useResetPassword() {
  return useMutation({
    mutationFn: async (body: { token: string; password: string }) => {
      await unwrap(resetPassword({ body }))
    },
  })
}

/** The token in the fragment of a password-reset link, or an empty string. */
export function resetTokenFromLocation(hash = window.location.hash): string {
  return hash.replace(/^#/, '')
}
