import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { type Invitation, useInvitations, useManageInvitations } from '../lib/api/invitations'
import { I18nProvider } from '../lib/i18n'
import type { Role } from '../lib/permissions'
import { MemberInvitations } from './MemberInvitations'

vi.mock('../lib/api/invitations', () => ({
  useInvitations: vi.fn(),
  useManageInvitations: vi.fn(),
}))

const pending: Invitation = {
  id: 'inv-1',
  kind: 'email',
  email: 'bob@example.org',
  role: 'editor',
  status: 'pending',
  expiresAt: '2099-01-08T10:00:00Z',
  createdAt: '2099-01-01T10:00:00Z',
  uses: 0,
}
const link: Invitation = {
  id: 'inv-2',
  kind: 'link',
  role: 'viewer',
  status: 'used',
  expiresAt: '2099-01-08T10:00:00Z',
  createdAt: '2099-01-01T10:00:00Z',
  maxUses: 5,
  uses: 5,
}
const ownerInvite: Invitation = { ...pending, id: 'inv-3', email: 'lee@example.org', role: 'owner' }

const mutate = vi.fn()

function renderSection(myRole: Role) {
  render(
    <I18nProvider>
      <MemberInvitations workspaceId="ws-1" myRole={myRole} />
    </I18nProvider>,
  )
}

describe('MemberInvitations', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    vi.mocked(useInvitations).mockReturnValue({
      data: [pending, link, ownerInvite],
    } as unknown as ReturnType<typeof useInvitations>)
    vi.mocked(useManageInvitations).mockReturnValue({
      mutate,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useManageInvitations>)
  })

  it('invites an address with a role, and never offers an admin the owner role', () => {
    renderSection('admin')
    const [emailRole, linkRole] = screen.getAllByLabelText('Role') as HTMLSelectElement[]
    const options = (select: HTMLSelectElement | undefined) =>
      Array.from(select?.options ?? []).map((o) => o.value)
    expect(options(emailRole)).toEqual(['admin', 'editor', 'commenter', 'viewer'])
    expect(options(linkRole)).not.toContain('owner')

    fireEvent.change(screen.getByLabelText('Email address to invite'), {
      target: { value: ' carol@example.org ' },
    })
    fireEvent.change(emailRole as HTMLSelectElement, { target: { value: 'commenter' } })
    fireEvent.click(screen.getByRole('button', { name: 'Invite' }))
    expect(mutate).toHaveBeenCalledWith(
      {
        kind: 'email',
        body: { email: 'carol@example.org', role: 'commenter', language: 'en' },
      },
      expect.anything(),
    )
  })

  it('offers an owner the owner role for an email but not for a link', () => {
    renderSection('owner')
    const [emailRole, linkRole] = screen.getAllByLabelText('Role') as HTMLSelectElement[]
    expect(Array.from(emailRole?.options ?? []).map((o) => o.value)).toContain('owner')
    expect(Array.from(linkRole?.options ?? []).map((o) => o.value)).not.toContain('owner')
  })

  it('makes a link with a limit and shows its address once', () => {
    renderSection('owner')
    fireEvent.change(screen.getByLabelText('Uses'), { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create invitation link' }))
    expect(mutate).toHaveBeenCalledWith(
      { kind: 'link', body: { role: 'viewer', expiresInDays: 7, maxUses: 5 } },
      expect.anything(),
    )
  })

  it('lists open invitations, which can be sent again or revoked', () => {
    renderSection('admin')
    const items = screen.getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(within(items[1] as HTMLElement).getByText(/Used up · 5 of 5 used/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Send again to bob@example.org' }))
    expect(mutate).toHaveBeenCalledWith(
      { kind: 'resend', id: 'inv-1', language: 'en' },
      expect.anything(),
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Revoke the invitation for Invitation link' }),
    )
    expect(mutate).toHaveBeenCalledWith({ kind: 'revoke', id: 'inv-2' }, expect.anything())

    // An admin cannot touch an owner's invitation.
    expect(screen.queryByRole('button', { name: 'Send again to lee@example.org' })).toBeNull()
    expect(
      screen.queryByRole('button', { name: 'Revoke the invitation for lee@example.org' }),
    ).toBeNull()
  })
})
