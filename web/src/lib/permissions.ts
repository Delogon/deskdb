import { useSession } from './api/queries'

/**
 * The actions of the server's role matrix (docs/PERMISSIONS.md). The server
 * checks every one of them; the app only hides what would be refused.
 */
export type Action =
  | 'workspace.read'
  | 'workspace.update'
  | 'members.manage'
  | 'schema.edit'
  | 'views.edit'
  | 'views.personal'
  | 'records.write'
  | 'comments.write'
  | 'share.manage'
  | 'webhooks.manage'
  | 'snapshots.manage'
  | 'data.import'
  | 'data.export'
  | 'trash.restore'
  | 'trash.purge'
  | 'security.manage'
  | 'automations.manage'
  | 'audit.read'
  | 'pgconn.own'
  | 'pgconn.manage'
  | 'page.read'
  | 'page.write'
  | 'page.access'

export type Role = 'owner' | 'admin' | 'editor' | 'commenter' | 'viewer'

export interface Permissions {
  role: Role | undefined
  /** Whether the signed-in user may take the action in the workspace. */
  can: (action: Action) => boolean
  /** Whether the role may change no data at all, which the app says plainly. */
  readOnly: boolean
}

/**
 * What the signed-in user may do in a workspace. Until the session is known
 * nothing is allowed, so no control flashes up and then disappears.
 */
export function usePermissions(workspaceId: string | undefined): Permissions {
  const { session } = useSession()
  const workspace = session?.workspaces?.find((ws) => ws.id === workspaceId)
  return permissionsOf(workspace)
}

/**
 * What the signed-in user may do in one base. The server answers the role
 * there (a base role may replace the workspace role, and granular rules take
 * structural actions away); until it does, the workspace role applies.
 */
export function usePermissionsIn(
  workspaceId: string | undefined,
  base: { role?: string; capabilities?: string[] | null } | undefined,
): Permissions {
  const workspace = usePermissions(workspaceId)
  if (!base?.role || !base.capabilities) return workspace
  return permissionsOf({ role: base.role as Role, capabilities: base.capabilities })
}

export function permissionsOf(
  workspace: { role: Role; capabilities: string[] } | undefined,
): Permissions {
  const allowed = new Set(workspace?.capabilities ?? [])
  const can = (action: Action) => allowed.has(action)
  return {
    role: workspace?.role,
    can,
    readOnly: workspace !== undefined && !can('records.write'),
  }
}
