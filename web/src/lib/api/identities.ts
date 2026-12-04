// Single sign-on: the ways to sign in, and the identities linked to the account.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AccountIdentities,
  type LinkedIdentity,
  linkIdentity,
  listIdentities,
  listSignInOptions,
  type SignInProvider,
  signInThroughProxy,
  unlinkIdentity,
} from './generated'
import { adoptSession } from './queries'

export type { AccountIdentities, LinkedIdentity, SignInProvider }

const identityKeys = {
  options: ['sign-in-options'] as const,
  identities: ['identities'] as const,
}

/** The identity providers the sign-in page offers, and whether a trusted proxy signed the person in. */
export function useSignInOptions() {
  return useQuery({
    queryKey: identityKeys.options,
    queryFn: async () => unwrap(listSignInOptions()),
    staleTime: 5 * 60_000,
  })
}

/** Signs in as the person the trusted reverse proxy names. */
export function useProxySignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async () => unwrap(signInThroughProxy()),
    onSuccess: (result) => {
      if (result.session) adoptSession(queryClient, result.session)
    },
  })
}

/** The caller's ways to sign in. */
export function useIdentities(enabled: boolean) {
  return useQuery({
    queryKey: identityKeys.identities,
    queryFn: async () => unwrap(listIdentities()),
    enabled,
  })
}

/** Starts linking a provider: the browser leaves for the provider and comes back. */
export function useLinkIdentity() {
  return useMutation({
    mutationFn: async (provider: SignInProvider['id']) =>
      unwrap(linkIdentity({ path: { provider } })),
    onSuccess: (start) => {
      window.location.assign(start.redirectUrl)
    },
  })
}

export function useUnlinkIdentity() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => unwrap(unlinkIdentity({ path: { id } })),
    onSettled: () => queryClient.invalidateQueries({ queryKey: identityKeys.identities }),
  })
}
