import {
  type QueryClient,
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { ApiError, unwrap } from './errors'
import { getSession, getSetupStatus, type SessionInfo, setup, signIn, signOut } from './generated'
import { keys } from './keys'

export const setupStatusOptions = queryOptions({
  queryKey: keys.setup,
  queryFn: async () => unwrap(getSetupStatus()),
  staleTime: 30_000,
  retry: false,
})

export function useSetupStatus() {
  return useQuery(setupStatusOptions)
}

export function useCompleteSetup() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      token: string
      email: string
      name: string
      password: string
      workspaceName?: string
    }) => unwrap(setup({ body: input })),
    onSuccess: (session) => {
      queryClient.setQueryData(keys.setup, { needsSetup: false })
      adoptSession(queryClient, session)
    },
  })
}

async function fetchSession(): Promise<SessionInfo | null> {
  try {
    return await unwrap(getSession())
  } catch (error) {
    // Nobody signed in is a state, not an error.
    if (error instanceof ApiError && error.unauthorized) {
      return null
    }
    throw error
  }
}

export const sessionOptions = queryOptions({
  queryKey: keys.session,
  queryFn: fetchSession,
  staleTime: 60_000,
  retry: false,
})

/** Who is signed in, and the workspaces they belong to. */
export function useSession() {
  const session = useQuery(sessionOptions)
  return { session: session.data ?? null, loading: session.isPending, error: session.error }
}

/** Puts a session in the page without asking the server, right after it was opened. */
export function adoptSession(queryClient: QueryClient, session: SessionInfo) {
  queryClient.setQueryData(keys.session, session)
}

/**
 * Signs in with a password. The answer is a session, or a request for the
 * account's second factor; the server keeps the pending sign-in in a cookie.
 */
export function useSignIn() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { email: string; password: string }) =>
      unwrap(signIn({ body: input })),
    onSuccess: (result) => {
      if (result.session) adoptSession(queryClient, result.session)
    },
  })
}

/** Signs out: on the server, and then everything remembered in the page. */
export function useSignOut() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => signOut(),
    onSettled: () => {
      queryClient.clear()
      queryClient.setQueryData(keys.session, null)
    },
  })
}
