// Two-factor authentication: the second step of signing in, passkeys, the
// authenticator app, recovery codes, and confirming who one is before a
// sensitive action.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createPasskey as createBrowserPasskey, getPasskey } from '../webauthn'
import { unwrap } from './errors'
import {
  completeSignIn,
  confirmTotp,
  createPasskey,
  deletePasskey,
  disableTotp,
  getPendingSignIn,
  getTwoFactor,
  type Passkey,
  passkeySignIn,
  reauthenticate,
  renamePasskey,
  replaceRecoveryCodes,
  type SessionSecurity,
  startPasskeyRegistration,
  startPasskeySignIn,
  startReauthentication,
  startSecondFactorPasskey,
  startTotp,
  type TotpEnrolment,
  type TwoFactorStatus,
  updateWorkspaceSecurity,
} from './generated'
import { adoptSession, keys } from './queries'

export type { Passkey, SessionSecurity, TotpEnrolment, TwoFactorStatus }

const twoFactorKey = ['two-factor'] as const

/** The second factors a pending sign-in may use. */
export function usePendingSignIn(enabled: boolean) {
  return useQuery({
    queryKey: ['pending-sign-in'],
    queryFn: async () => unwrap(getPendingSignIn()),
    enabled,
    retry: false,
  })
}

/** Finishes a pending sign-in with a code, a recovery code or a passkey. */
export function useCompleteSignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (
      input: { code: string } | { recoveryCode: string } | { passkey: true },
    ): Promise<Awaited<ReturnType<typeof finish>>> => {
      if ('passkey' in input) {
        const options = await unwrap(startSecondFactorPasskey())
        return finish({ passkey: await getPasskey(options.publicKey) })
      }
      return finish(input)
    },
    onSuccess: (session) => adoptSession(queryClient, session),
  })
}

function finish(body: { code?: string; recoveryCode?: string; passkey?: Record<string, unknown> }) {
  return unwrap(completeSignIn({ body }))
}

/** Signs in with a passkey alone. */
export function usePasskeySignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      const options = await unwrap(startPasskeySignIn())
      const credential = await getPasskey(options.publicKey)
      return unwrap(passkeySignIn({ body: { credential } }))
    },
    onSuccess: (session) => adoptSession(queryClient, session),
  })
}

/** The caller's second factors. */
export function useTwoFactor(enabled: boolean) {
  return useQuery({
    queryKey: twoFactorKey,
    queryFn: async () => unwrap(getTwoFactor()),
    enabled,
  })
}

/** After a change to the factors, the status and the session say something new. */
function useRefresh() {
  const queryClient = useQueryClient()
  return () => {
    void queryClient.invalidateQueries({ queryKey: twoFactorKey })
    void queryClient.invalidateQueries({ queryKey: keys.session })
  }
}

export function useStartTotp() {
  return useMutation({ mutationFn: async () => unwrap(startTotp()) })
}

export function useConfirmTotp() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async (code: string) => unwrap(confirmTotp({ body: { code } })),
    onSuccess: refresh,
  })
}

export function useDisableTotp() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async () => unwrap(disableTotp()),
    onSuccess: refresh,
  })
}

export function useReplaceRecoveryCodes() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async () => unwrap(replaceRecoveryCodes()),
    onSuccess: refresh,
  })
}

/** Adds a passkey: the browser makes it, the server checks and keeps it. */
export function useAddPasskey() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async (name: string) => {
      const options = await unwrap(startPasskeyRegistration())
      const credential = await createBrowserPasskey(options.publicKey)
      return unwrap(createPasskey({ body: { name, credential } }))
    },
    onSuccess: refresh,
  })
}

export function useRenamePasskey() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async (input: { id: string; name: string }) =>
      unwrap(renamePasskey({ path: { passkeyId: input.id }, body: { name: input.name } })),
    onSuccess: refresh,
  })
}

export function useDeletePasskey() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async (id: string) => unwrap(deletePasskey({ path: { passkeyId: id } })),
    onSuccess: refresh,
  })
}

/** Confirms who the signed-in person is, so sensitive actions are allowed for a while. */
export function useReauthenticate() {
  const refresh = useRefresh()
  return useMutation({
    mutationFn: async (input: { password: string } | { code: string } | { passkey: true }) => {
      if ('passkey' in input) {
        const options = await unwrap(startReauthentication())
        return unwrap(reauthenticate({ body: { passkey: await getPasskey(options.publicKey) } }))
      }
      return unwrap(reauthenticate({ body: input }))
    },
    onSuccess: refresh,
  })
}

/** Requires, or stops requiring, two-factor authentication in a workspace. */
export function useWorkspaceSecurity(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (requireTwoFactor: boolean) =>
      unwrap(
        updateWorkspaceSecurity({
          path: { workspaceId: workspaceId ?? '' },
          body: { requireTwoFactor },
        }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.session }),
  })
}
