import { Copy, Link2, Mail, RotateCw, X } from 'lucide-react'
import { useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import {
  type Invitation,
  type InvitationLinkCreated,
  useInvitations,
  useManageInvitations,
} from '../lib/api/invitations'
import { fill, type Messages, useI18n } from '../lib/i18n'
import type { Role } from '../lib/permissions'
import { roleLabel } from './MembersModal'
import { useToast } from './Toast'

const LINK_DAYS = [1, 7, 30, 90]
const LINK_USES = [0, 1, 5, 25, 100]

const fieldClass =
  'rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1.5 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const iconButtonClass =
  'inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

function describeInvitation(inv: Invitation, t: Messages, locale: string): string {
  const parts: string[] = []
  if (inv.status === 'expired') parts.push(t.inviteStatusExpired)
  else if (inv.status === 'used') parts.push(t.inviteStatusUsed)
  else
    parts.push(fill(t.inviteExpires, { date: new Date(inv.expiresAt).toLocaleDateString(locale) }))
  if (inv.kind === 'link') {
    parts.push(
      inv.maxUses
        ? fill(t.inviteLinkUses, { uses: String(inv.uses), max: String(inv.maxUses) })
        : fill(t.inviteLinkUsesUnlimited, { uses: String(inv.uses) }),
    )
  }
  return parts.join(' · ')
}

/**
 * Inviting people to a workspace, for owners and admins: by email, or with a
 * link whose address is shown once. Lists the invitations still open, which
 * can be sent again or revoked.
 */
export function MemberInvitations({
  workspaceId,
  myRole,
}: {
  workspaceId: string | undefined
  myRole: Role | undefined
}) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const invitations = useInvitations(workspaceId, true)
  const manage = useManageInvitations(workspaceId)
  const [email, setEmail] = useState('')
  const [emailRole, setEmailRole] = useState<Role>('editor')
  const [linkRole, setLinkRole] = useState<Exclude<Role, 'owner'>>('viewer')
  const [linkDays, setLinkDays] = useState(7)
  const [linkUses, setLinkUses] = useState(0)
  const [created, setCreated] = useState<InvitationLinkCreated>()
  const emailId = useId()
  const roleId = useId()
  const linkRoleId = useId()
  const daysId = useId()
  const usesId = useId()

  // Only an owner invites an owner; a link never makes one.
  const emailRoles: Role[] = (['owner', 'admin', 'editor', 'commenter', 'viewer'] as Role[]).filter(
    (role) => role !== 'owner' || myRole === 'owner',
  )
  const linkRoles: Exclude<Role, 'owner'>[] = ['admin', 'editor', 'commenter', 'viewer']

  const copy = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url)
      notify(t.inviteLinkCopied)
    } catch {
      notify(t.gridBulkCopyFailed, 'error')
    }
  }

  return (
    <section className="mt-5 border-t border-[var(--db-border-subtle)] pt-4">
      <h3 className="mb-3 text-sm font-semibold">{t.inviteTitle}</h3>
      {(manage.error ?? invitations.error) ? (
        <div
          role="alert"
          className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(manage.error ?? invitations.error)}
        </div>
      ) : null}

      <form
        className="mb-3 flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          manage.mutate(
            { kind: 'email', body: { email: email.trim(), role: emailRole, language: locale } },
            {
              onSuccess: () => {
                setEmail('')
                notify(t.inviteSent)
              },
            },
          )
        }}
      >
        <div className="min-w-0 flex-1">
          <label htmlFor={emailId} className="mb-1 block text-xs text-[var(--db-text-muted)]">
            {t.inviteEmail}
          </label>
          <input
            id={emailId}
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            className={`${fieldClass} w-full`}
          />
        </div>
        <div>
          <label htmlFor={roleId} className="mb-1 block text-xs text-[var(--db-text-muted)]">
            {t.inviteRole}
          </label>
          <select
            id={roleId}
            value={emailRole}
            onChange={(e) => setEmailRole(e.target.value as Role)}
            className={fieldClass}
          >
            {emailRoles.map((role) => (
              <option key={role} value={role}>
                {roleLabel(role, t)}
              </option>
            ))}
          </select>
        </div>
        <button type="submit" className={buttonClass} disabled={manage.isPending}>
          <Mail aria-hidden="true" className="h-3.5 w-3.5" />
          {t.inviteSend}
        </button>
      </form>

      <form
        className="mb-3 flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          manage.mutate(
            {
              kind: 'link',
              body: {
                role: linkRole,
                expiresInDays: linkDays,
                ...(linkUses > 0 ? { maxUses: linkUses } : {}),
              },
            },
            { onSuccess: (link) => setCreated(link) },
          )
        }}
      >
        <div>
          <label htmlFor={linkRoleId} className="mb-1 block text-xs text-[var(--db-text-muted)]">
            {t.inviteRole}
          </label>
          <select
            id={linkRoleId}
            value={linkRole}
            onChange={(e) => setLinkRole(e.target.value as Exclude<Role, 'owner'>)}
            className={fieldClass}
          >
            {linkRoles.map((role) => (
              <option key={role} value={role}>
                {roleLabel(role, t)}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={daysId} className="mb-1 block text-xs text-[var(--db-text-muted)]">
            {t.inviteLinkDays}
          </label>
          <select
            id={daysId}
            value={linkDays}
            onChange={(e) => setLinkDays(Number(e.target.value))}
            className={fieldClass}
          >
            {LINK_DAYS.map((n) => (
              <option key={n} value={n}>
                {fill(t.apiTokenDays, { n: String(n) })}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor={usesId} className="mb-1 block text-xs text-[var(--db-text-muted)]">
            {t.inviteLinkMaxUses}
          </label>
          <select
            id={usesId}
            value={linkUses}
            onChange={(e) => setLinkUses(Number(e.target.value))}
            className={fieldClass}
          >
            {LINK_USES.map((n) => (
              <option key={n} value={n}>
                {n === 0 ? t.inviteLinkUnlimited : String(n)}
              </option>
            ))}
          </select>
        </div>
        <button type="submit" className={buttonClass} disabled={manage.isPending}>
          <Link2 aria-hidden="true" className="h-3.5 w-3.5" />
          {t.inviteLinkCreate}
        </button>
      </form>

      {created ? (
        <div className="mb-3 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-muted)] p-3">
          <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.inviteLinkHint}</p>
          <div className="flex items-center gap-2">
            <input
              readOnly
              aria-label={t.inviteLinkLabel}
              value={created.url}
              onFocus={(e) => e.currentTarget.select()}
              className={`${fieldClass} min-w-0 flex-1 font-mono text-xs`}
            />
            <button type="button" className={buttonClass} onClick={() => void copy(created.url)}>
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              {t.inviteLinkCopy}
            </button>
          </div>
        </div>
      ) : null}

      {(invitations.data ?? []).length > 0 ? (
        <>
          <h4 className="mt-4 mb-1 text-xs font-medium text-[var(--db-text-muted)]">
            {t.invitePending}
          </h4>
          <ul className="divide-y divide-[var(--db-border-subtle)]">
            {(invitations.data ?? []).map((inv) => {
              const label = inv.kind === 'email' ? (inv.email ?? '') : t.inviteLinkLabel
              const mayTouch = inv.role !== 'owner' || myRole === 'owner'
              return (
                <li key={inv.id} className="flex items-center justify-between gap-3 py-2">
                  <div className="min-w-0">
                    <p className="truncate text-sm">
                      {label}
                      <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs text-[var(--db-text-muted)]">
                        {roleLabel(inv.role, t)}
                      </span>
                    </p>
                    <p className="truncate text-xs text-[var(--db-text-muted)]">
                      {describeInvitation(inv, t, locale)}
                    </p>
                  </div>
                  {mayTouch ? (
                    <div className="flex shrink-0 items-center gap-1">
                      {inv.kind === 'email' ? (
                        <button
                          type="button"
                          className={iconButtonClass}
                          disabled={manage.isPending}
                          aria-label={fill(t.inviteResend, { email: label })}
                          title={fill(t.inviteResend, { email: label })}
                          onClick={() =>
                            manage.mutate(
                              { kind: 'resend', id: inv.id, language: locale },
                              { onSuccess: () => notify(t.inviteResent) },
                            )
                          }
                        >
                          <RotateCw aria-hidden="true" className="h-3.5 w-3.5" />
                        </button>
                      ) : null}
                      <button
                        type="button"
                        className={iconButtonClass}
                        disabled={manage.isPending}
                        aria-label={fill(t.inviteRevoke, { name: label })}
                        title={fill(t.inviteRevoke, { name: label })}
                        onClick={() =>
                          manage.mutate(
                            { kind: 'revoke', id: inv.id },
                            { onSuccess: () => notify(t.inviteRevoked, 'info') },
                          )
                        }
                      >
                        <X aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ) : null}
                </li>
              )
            })}
          </ul>
        </>
      ) : null}
    </section>
  )
}
