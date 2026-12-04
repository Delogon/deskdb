import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api/errors'
import { useSignInOptions } from '../lib/api/identities'
import {
  type InvitationPreview,
  invitationTokenFromLocation,
  useAcceptInvitation,
  useInvitationPreview,
  useInvitationSingleSignOn,
  useRegisterWithInvitation,
  useRequestInvitation,
} from '../lib/api/invitations'
import { useSession } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { InvitePage } from './InvitePage'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))
vi.mock('../lib/api/queries', () => ({ useSession: vi.fn() }))
vi.mock('../lib/api/identities', () => ({ useSignInOptions: vi.fn() }))
vi.mock('../lib/api/invitations', () => ({
  forgetInvitation: vi.fn(),
  invitationTokenFromLocation: vi.fn(),
  useAcceptInvitation: vi.fn(),
  useInvitationPreview: vi.fn(),
  useInvitationSingleSignOn: vi.fn(),
  useRegisterWithInvitation: vi.fn(),
  useRequestInvitation: vi.fn(),
}))

const TOKEN = 'inv_abcdefghijklmnopqrstuvwxyz'
const emailInvite: InvitationPreview = {
  workspaceName: 'Home',
  invitedBy: 'Ada',
  kind: 'email',
  role: 'editor',
  email: 'bob@example.org',
  expiresAt: '2099-01-08T10:00:00Z',
  expired: false,
  accountExists: false,
}

const accept = vi.fn()
const register = vi.fn()
const request = vi.fn()
const sso = vi.fn()

function mutation(mutate: ReturnType<typeof vi.fn>, extra: object = {}) {
  return { mutate, isPending: false, isSuccess: false, error: null, ...extra }
}

function setup(preview: Partial<ReturnType<typeof useInvitationPreview>>, signedInAs?: string) {
  vi.mocked(useInvitationPreview).mockReturnValue(
    preview as unknown as ReturnType<typeof useInvitationPreview>,
  )
  vi.mocked(useSession).mockReturnValue({
    session: signedInAs
      ? { user: { id: 'u-1', email: signedInAs, name: 'Someone', isAdmin: false }, workspaces: [] }
      : null,
    loading: false,
  } as unknown as ReturnType<typeof useSession>)
  render(
    <I18nProvider>
      <InvitePage />
    </I18nProvider>,
  )
}

describe('InvitePage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    for (const fn of [accept, register, request, sso, navigate]) fn.mockReset()
    vi.mocked(invitationTokenFromLocation).mockReturnValue(TOKEN)
    vi.mocked(useSignInOptions).mockReturnValue({
      data: { providers: [{ id: 'oidc', name: 'Company login', startUrl: '/x' }], proxy: false },
    } as unknown as ReturnType<typeof useSignInOptions>)
    vi.mocked(useAcceptInvitation).mockReturnValue(
      mutation(accept) as unknown as ReturnType<typeof useAcceptInvitation>,
    )
    vi.mocked(useRegisterWithInvitation).mockReturnValue(
      mutation(register) as unknown as ReturnType<typeof useRegisterWithInvitation>,
    )
    vi.mocked(useRequestInvitation).mockReturnValue(
      mutation(request) as unknown as ReturnType<typeof useRequestInvitation>,
    )
    vi.mocked(useInvitationSingleSignOn).mockReturnValue(
      mutation(sso) as unknown as ReturnType<typeof useInvitationSingleSignOn>,
    )
  })

  it('opens an account for the invited address', () => {
    setup({ data: emailInvite })
    expect(screen.getByText('Ada invited you to Home as Editor.')).toBeTruthy()
    expect(screen.getByText('Create your account for bob@example.org.')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: ' Bob ' } })
    fireEvent.change(screen.getByLabelText('Password'), {
      target: { value: 'correct horse battery' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Create account and join' }))
    expect(register).toHaveBeenCalledWith(
      { token: TOKEN, name: 'Bob', password: 'correct horse battery' },
      expect.anything(),
    )
  })

  it('signs in through a provider to accept', () => {
    setup({ data: emailInvite })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with Company login' }))
    expect(sso).toHaveBeenCalledWith({ provider: 'oidc', token: TOKEN })
  })

  it('sends an existing account to sign in first', () => {
    setup({ data: { ...emailInvite, accountExists: true } })
    expect(screen.queryByLabelText('Password')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Sign in to accept' }))
    expect(navigate).toHaveBeenCalledWith({ to: '/sign-in' })
  })

  it('accepts as the signed-in person, but not for another address', () => {
    setup({ data: emailInvite }, 'bob@example.org')
    fireEvent.click(screen.getByRole('button', { name: 'Join Home' }))
    expect(accept).toHaveBeenCalledWith(TOKEN, expect.anything())
  })

  it('says when the invitation is for another address', () => {
    setup({ data: emailInvite }, 'mallory@example.org')
    expect(screen.queryByRole('button', { name: 'Join Home' })).toBeNull()
    expect(screen.getByText(/sent to bob@example.org/)).toBeTruthy()
  })

  it('asks for an invitation by email through a link', () => {
    setup({ data: { ...emailInvite, kind: 'link', email: undefined } })
    fireEvent.change(screen.getByLabelText('Email address'), {
      target: { value: 'ivy@example.org' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send me an invitation' }))
    expect(request).toHaveBeenCalledWith({
      token: TOKEN,
      email: 'ivy@example.org',
      language: 'en',
    })
  })

  it('says when an invitation expired or is not valid', () => {
    setup({ data: { ...emailInvite, expired: true } })
    expect(screen.getByText(/has expired/)).toBeTruthy()
  })

  it('says when a token is unknown', () => {
    setup({ error: new ApiError(404, 'invitation not found') })
    expect(screen.getByText(/is not valid/)).toBeTruthy()
  })
})
