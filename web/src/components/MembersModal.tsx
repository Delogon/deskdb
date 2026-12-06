import { LogOut, UserMinus } from 'lucide-react'
import { describe as describeError } from '../lib/api/errors'
import { useManageMembers, useSession, useWorkspaceMembers } from '../lib/api/queries'
import { useWorkspaceSecurity } from '../lib/api/twoFactor'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { type Role, usePermissions } from '../lib/permissions'
import { MemberInvitations } from './MemberInvitations'
import { Modal } from './Modal'
import { PersonalDataSwitch } from './PersonalDataSwitch'
import { useToast } from './Toast'

const ROLES: Role[] = ['owner', 'admin', 'editor', 'commenter', 'viewer']

export function roleLabel(role: Role, t: Messages): string {
  switch (role) {
    case 'owner':
      return t.roleOwner
    case 'admin':
      return t.roleAdmin
    case 'editor':
      return t.roleEditor
    case 'commenter':
      return t.roleCommenter
    case 'viewer':
      return t.roleViewer
  }
}

function roleHint(role: Role, t: Messages): string {
  switch (role) {
    case 'owner':
      return t.roleOwnerHint
    case 'admin':
      return t.roleAdminHint
    case 'editor':
      return t.roleEditorHint
    case 'commenter':
      return t.roleCommenterHint
    case 'viewer':
      return t.roleViewerHint
  }
}

/**
 * The members of a workspace. Owners and admins change roles and remove
 * members; only an owner touches an owner. Everyone may leave. The server
 * enforces all of it, and refuses to leave a workspace without an owner.
 */
export function MembersModal({
  open,
  onClose,
  workspaceId,
  onLeft,
}: {
  open: boolean
  onClose: () => void
  workspaceId: string | undefined
  onLeft?: () => void
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const members = useWorkspaceMembers(open ? workspaceId : undefined)
  const manage = useManageMembers(workspaceId)
  const { role: myRole, can } = usePermissions(workspaceId)
  const me = session?.user.id
  const canManage = can('members.manage')
  const security = useWorkspaceSecurity(workspaceId)
  const workspace = session?.workspaces?.find((w) => w.id === workspaceId)

  // What the signed-in member may do with another member of a role.
  const mayChange = (role: Role) => canManage && (role !== 'owner' || myRole === 'owner')
  const assignable = ROLES.filter((role) => role !== 'owner' || myRole === 'owner')

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.members}
      closeLabel={t.close}
      maxWidthClass="max-w-xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.membersSubtitle}</p>
      {(manage.error ?? members.error) ? (
        <div
          role="alert"
          className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(manage.error ?? members.error)}
        </div>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(members.data ?? []).map((member) => {
          const self = member.id === me
          return (
            <li key={member.id} className="flex items-center justify-between gap-3 py-2.5">
              <div className="min-w-0">
                <p className="truncate text-sm font-medium">
                  {member.name}
                  {self ? (
                    <span className="ml-1.5 text-xs font-normal text-[var(--db-text-muted)]">
                      ({t.memberYou})
                    </span>
                  ) : null}
                </p>
                <p className="truncate text-xs text-[var(--db-text-muted)]">{member.email}</p>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <PersonalDataSwitch
                  workspaceId={workspaceId}
                  userId={member.id}
                  name={member.name}
                  memberRole={member.role}
                  allowed={member.personalData}
                  canChange={canManage}
                />
                {mayChange(member.role) ? (
                  <select
                    aria-label={fill(t.memberRole, { name: member.name })}
                    value={member.role}
                    disabled={manage.isPending}
                    onChange={(e) =>
                      manage.mutate(
                        { kind: 'role', userId: member.id, role: e.target.value as Role },
                        { onSuccess: () => notify(t.memberRoleChanged) },
                      )
                    }
                    className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs"
                  >
                    {assignable.map((role) => (
                      <option key={role} value={role} title={roleHint(role, t)}>
                        {roleLabel(role, t)}
                      </option>
                    ))}
                  </select>
                ) : (
                  <span
                    title={roleHint(member.role, t)}
                    className="rounded-full bg-[var(--db-surface-muted)] px-2.5 py-0.5 text-xs font-medium text-[var(--db-text-muted)]"
                  >
                    {roleLabel(member.role, t)}
                  </span>
                )}
                {self ? (
                  <button
                    type="button"
                    disabled={manage.isPending}
                    onClick={() =>
                      manage.mutate(
                        { kind: 'leave' },
                        {
                          onSuccess: () => {
                            notify(t.leftWorkspace, 'info')
                            onClose()
                            onLeft?.()
                          },
                        },
                      )
                    }
                    aria-label={t.leaveWorkspace}
                    title={t.leaveWorkspace}
                    className="inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
                  >
                    <LogOut aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                ) : mayChange(member.role) ? (
                  <button
                    type="button"
                    disabled={manage.isPending}
                    onClick={() =>
                      manage.mutate(
                        { kind: 'remove', userId: member.id },
                        { onSuccess: () => notify(t.memberRemoved, 'info') },
                      )
                    }
                    aria-label={fill(t.memberRemove, { name: member.name })}
                    title={fill(t.memberRemove, { name: member.name })}
                    className="inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
                  >
                    <UserMinus aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                ) : null}
              </div>
            </li>
          )
        })}
      </ul>
      {workspace && can('security.manage') ? (
        <section className="mt-5 border-t border-[var(--db-border-subtle)] pt-4">
          <h3 className="mb-2 text-sm font-semibold">{t.workspaceSecurity}</h3>
          {security.error ? (
            <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
              {describeError(security.error)}
            </p>
          ) : null}
          <label className="flex items-start gap-2 text-sm">
            <input
              type="checkbox"
              checked={workspace.requireTwoFactor}
              disabled={security.isPending}
              onChange={(e) =>
                security.mutate(e.target.checked, {
                  onSuccess: () => notify(t.workspaceSecuritySaved, 'success'),
                })
              }
              className="mt-0.5"
            />
            <span>
              <span className="font-medium">{t.workspaceRequireTwoFactor}</span>
              <span className="block text-xs text-[var(--db-text-muted)]">
                {t.workspaceRequireTwoFactorHint}
              </span>
            </span>
          </label>
        </section>
      ) : null}
      {open && canManage ? <MemberInvitations workspaceId={workspaceId} myRole={myRole} /> : null}
    </Modal>
  )
}
