// Invitations: inviting people to a workspace, and joining through an invitation.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  acceptInvitation,
  createInvitation,
  createInvitationLink,
  type Invitation,
  type InvitationCreate,
  type InvitationLinkCreate,
  type InvitationLinkCreated,
  type InvitationPreview,
  listInvitations,
  previewInvitation,
  registerWithInvitation,
  requestInvitation,
  resendInvitation,
  revokeInvitation,
  startInvitationSingleSignOn,
} from './generated'
import { adoptSession, keys } from './queries'

export type { Invitation, InvitationLinkCreated, InvitationPreview }

const invitationKeys = {
  list: (workspaceId: string) => ['invitations', workspaceId] as const,
  preview: (token: string) => ['invitation-preview', token] as const,
}

/** The open invitations of a workspace, for those who may manage members. */
export function useInvitations(workspaceId: string | undefined, enabled: boolean) {
  return useQuery({
    queryKey: invitationKeys.list(workspaceId ?? ''),
    queryFn: async () => unwrap(listInvitations({ path: { workspaceId: workspaceId ?? '' } })),
    enabled: enabled && workspaceId !== undefined,
  })
}

export type InvitationChange =
  | { kind: 'email'; body: InvitationCreate }
  | { kind: 'link'; body: InvitationLinkCreate }
  | { kind: 'resend'; id: string; language?: string }
  | { kind: 'revoke'; id: string }

/**
 * Invites an address, makes a link, sends an invitation again or revokes
 * one. A new link answers with its URL, which is never shown again.
 */
export function useManageInvitations(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (change: InvitationChange): Promise<InvitationLinkCreated | undefined> => {
      const path = { workspaceId: workspaceId ?? '' }
      switch (change.kind) {
        case 'email':
          await unwrap(createInvitation({ path, body: change.body }))
          return undefined
        case 'link':
          return unwrap(createInvitationLink({ path, body: change.body }))
        case 'resend':
          await unwrap(
            resendInvitation({
              path: { ...path, invitationId: change.id },
              query: change.language ? { language: change.language } : undefined,
            }),
          )
          return undefined
        case 'revoke':
          await unwrap(revokeInvitation({ path: { ...path, invitationId: change.id } }))
          return undefined
      }
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: invitationKeys.list(workspaceId ?? '') })
    },
  })
}

/** What an invitation token invites to. */
export function useInvitationPreview(token: string | undefined) {
  return useQuery({
    queryKey: invitationKeys.preview(token ?? ''),
    queryFn: async () => unwrap(previewInvitation({ body: { token: token ?? '' } })),
    enabled: Boolean(token),
    retry: false,
  })
}

/** Joins the workspace as the signed-in person. */
export function useAcceptInvitation() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (token: string) => unwrap(acceptInvitation({ body: { token } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.session }),
  })
}

/** Opens an account through an email invitation, and signs it in. */
export function useRegisterWithInvitation() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: { token: string; name: string; password: string }) =>
      unwrap(registerWithInvitation({ body })),
    onSuccess: (session) => adoptSession(queryClient, session),
  })
}

/** Asks for an invitation by email through a link. */
export function useRequestInvitation() {
  return useMutation({
    mutationFn: async (body: { token: string; email: string; language?: string }) =>
      unwrap(requestInvitation({ body })),
  })
}

/** Signs in through a provider and accepts the invitation on the way back. */
export function useInvitationSingleSignOn() {
  return useMutation({
    mutationFn: async ({ provider, token }: { provider: string; token: string }) =>
      unwrap(startInvitationSingleSignOn({ path: { provider }, body: { token } })),
    onSuccess: (start) => {
      window.location.assign(start.redirectUrl)
    },
  })
}

/** Where a token waits while its holder signs in first. */
const PENDING_KEY = 'deskdb_pending_invitation'

export function rememberInvitation(token: string) {
  try {
    sessionStorage.setItem(PENDING_KEY, token)
  } catch {
    // Without storage the person opens the link again after signing in.
  }
}

export function pendingInvitation(): string | undefined {
  try {
    return sessionStorage.getItem(PENDING_KEY) ?? undefined
  } catch {
    return undefined
  }
}

export function forgetInvitation() {
  try {
    sessionStorage.removeItem(PENDING_KEY)
  } catch {
    // Nothing to forget.
  }
}

/** Reads the token from the address, where it travels after the #, or from where it waited. */
export function invitationTokenFromLocation(): string | undefined {
  const hash = window.location.hash.replace(/^#/, '')
  if (hash.startsWith('inv_')) {
    rememberInvitation(hash)
    // Out of the address bar, so it is not shared by accident.
    window.history.replaceState(window.history.state, '', window.location.pathname)
    return hash
  }
  return pendingInvitation()
}
