import { ChevronDown, ChevronRight } from 'lucide-react'
import { useEffect, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { type BasePermissions, useBasePermissions, useChangePermissions } from '../lib/api/queries'
import { fill, type Messages, useI18n } from '../lib/i18n'
import type { Role } from '../lib/permissions'
import { roleLabel } from './MembersModal'
import { Modal } from './Modal'
import { useToast } from './Toast'

/** The roles that base roles and table and field rules apply to. */
const RESTRICTED: Array<'editor' | 'commenter' | 'viewer'> = ['editor', 'commenter', 'viewer']

type TableRules = NonNullable<BasePermissions['tables']>[number]
type TableAccess = TableRules['access']
type FieldAccess = NonNullable<TableRules['fields']>[number]['access']
type FieldAccessValue = FieldAccess['editor']

function fieldAccessLabel(access: FieldAccessValue, t: Messages): string {
  switch (access) {
    case 'edit':
      return t.permissionsAccessEdit
    case 'read_only':
      return t.permissionsAccessReadOnly
    case 'hide':
      return t.permissionsAccessHide
  }
}

const selectClass =
  'rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs disabled:opacity-60'

/**
 * Granular permissions of one base (docs/PERMISSIONS.md): each member's role
 * in the base, and per role whether a table is hidden and whether a field is
 * read-only or hidden. Only owners and admins open it; the server enforces
 * every rule wherever data leaves it.
 */
export function PermissionsModal({
  open,
  onClose,
  baseId,
  baseName,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  baseName: string
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const permissions = useBasePermissions(baseId, open)
  const change = useChangePermissions(baseId)
  const restricted = (role: Role) => role === 'editor' || role === 'commenter' || role === 'viewer'

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={fill(t.permissionsTitle, { name: baseName })}
      closeLabel={t.close}
      maxWidthClass="max-w-3xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.permissionsSubtitle}</p>
      {(change.error ?? permissions.error) ? (
        <div
          role="alert"
          className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(change.error ?? permissions.error)}
        </div>
      ) : null}

      <section aria-labelledby="permissions-roles" className="mb-6">
        <h3 id="permissions-roles" className="text-sm font-semibold">
          {t.permissionsBaseRoles}
        </h3>
        <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.permissionsBaseRolesHint}</p>
        <ul className="divide-y divide-[var(--db-border-subtle)]">
          {(permissions.data?.members ?? []).map((member) => (
            <li key={member.userId} className="flex items-center justify-between gap-3 py-2">
              <div className="min-w-0">
                <p className="truncate text-sm font-medium">{member.name}</p>
                <p className="truncate text-xs text-[var(--db-text-muted)]">{member.email}</p>
              </div>
              {restricted(member.workspaceRole) ? (
                <select
                  aria-label={fill(t.permissionsBaseRoleFor, { name: member.name })}
                  value={member.baseRole || 'workspace'}
                  disabled={change.isPending}
                  onChange={(e) =>
                    change.mutate(
                      {
                        kind: 'baseRole',
                        userId: member.userId,
                        role: e.target.value as 'workspace' | 'editor' | 'commenter' | 'viewer',
                      },
                      { onSuccess: () => notify(t.permissionsSaved) },
                    )
                  }
                  className={selectClass}
                >
                  <option value="workspace">
                    {fill(t.permissionsWorkspaceRole, {
                      role: roleLabel(member.workspaceRole, t),
                    })}
                  </option>
                  {RESTRICTED.map((role) => (
                    <option key={role} value={role}>
                      {roleLabel(role, t)}
                    </option>
                  ))}
                </select>
              ) : (
                <span className="rounded-full bg-[var(--db-surface-muted)] px-2.5 py-0.5 text-xs font-medium text-[var(--db-text-muted)]">
                  {roleLabel(member.workspaceRole, t)}
                </span>
              )}
            </li>
          ))}
        </ul>
      </section>

      <section aria-labelledby="permissions-tables">
        <h3 id="permissions-tables" className="text-sm font-semibold">
          {t.permissionsTables}
        </h3>
        <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.permissionsTablesHint}</p>
        <div className="space-y-2">
          {(permissions.data?.tables ?? []).map((table) => (
            <TableRulesEditor
              key={table.tableId}
              table={table}
              pending={change.isPending}
              onSave={(body) =>
                change.mutate(
                  { kind: 'table', tableId: table.tableId, body },
                  { onSuccess: () => notify(t.permissionsSaved) },
                )
              }
            />
          ))}
        </div>
      </section>
    </Modal>
  )
}

/** The rules of one table and its fields, saved together. */
function TableRulesEditor({
  table,
  pending,
  onSave,
}: {
  table: TableRules
  pending: boolean
  onSave: (body: {
    access: TableAccess
    fields: Array<{ fieldId: string; access: FieldAccess }>
  }) => void
}) {
  const { t } = useI18n()
  const [expanded, setExpanded] = useState(false)
  const [access, setAccess] = useState<TableAccess>(table.access)
  const [fields, setFields] = useState(() =>
    Object.fromEntries((table.fields ?? []).map((f) => [f.fieldId, f.access])),
  )
  // What the server answers after a save is the truth.
  useEffect(() => {
    setAccess(table.access)
    setFields(Object.fromEntries((table.fields ?? []).map((f) => [f.fieldId, f.access])))
  }, [table])

  const save = () =>
    onSave({
      access,
      fields: Object.entries(fields)
        .filter(([, a]) => a.editor !== 'edit' || a.commenter !== 'edit' || a.viewer !== 'edit')
        .map(([fieldId, a]) => ({ fieldId, access: a })),
    })

  return (
    <div className="rounded-lg border border-[var(--db-border)]">
      <div className="flex flex-wrap items-center gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          aria-label={fill(t.permissionsFields, { name: table.name })}
          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)]"
        >
          {expanded ? (
            <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
          ) : (
            <ChevronRight aria-hidden="true" className="h-3.5 w-3.5" />
          )}
        </button>
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{table.name}</span>
        {RESTRICTED.map((role) => (
          <select
            key={role}
            aria-label={fill(t.permissionsTableAccess, {
              role: roleLabel(role, t),
              name: table.name,
            })}
            title={roleLabel(role, t)}
            value={access[role]}
            disabled={pending}
            onChange={(e) => setAccess({ ...access, [role]: e.target.value as 'edit' | 'hide' })}
            className={selectClass}
          >
            <option value="edit">
              {roleLabel(role, t)}: {t.permissionsAccessEdit}
            </option>
            <option value="hide">
              {roleLabel(role, t)}: {t.permissionsAccessHide}
            </option>
          </select>
        ))}
        <button
          type="button"
          onClick={save}
          disabled={pending}
          aria-label={fill(t.permissionsSaveTable, { name: table.name })}
          className="rounded-md bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-white disabled:opacity-60"
        >
          {t.save}
        </button>
      </div>
      {expanded ? (
        <ul className="divide-y divide-[var(--db-border-subtle)] border-t border-[var(--db-border-subtle)]">
          {(table.fields ?? []).map((field) => {
            const current = fields[field.fieldId] ?? field.access
            return (
              <li
                key={field.fieldId}
                className="flex flex-wrap items-center gap-2 px-3 py-1.5 pl-11"
              >
                <span className="min-w-0 flex-1 truncate text-xs">
                  {field.name}
                  {field.isPrimary ? (
                    <span className="ml-1.5 text-[var(--db-text-muted)]">
                      ({t.permissionsPrimary})
                    </span>
                  ) : null}
                </span>
                {RESTRICTED.map((role) => (
                  <select
                    key={role}
                    aria-label={fill(t.permissionsFieldAccess, {
                      role: roleLabel(role, t),
                      name: field.name,
                    })}
                    title={roleLabel(role, t)}
                    value={current[role]}
                    disabled={pending}
                    onChange={(e) =>
                      setFields({
                        ...fields,
                        [field.fieldId]: { ...current, [role]: e.target.value as FieldAccessValue },
                      })
                    }
                    className={selectClass}
                  >
                    {(['edit', 'read_only', 'hide'] as const)
                      .filter((a) => a !== 'hide' || !field.isPrimary)
                      .map((a) => (
                        <option key={a} value={a}>
                          {roleLabel(role, t)}: {fieldAccessLabel(a, t)}
                        </option>
                      ))}
                  </select>
                ))}
              </li>
            )
          })}
        </ul>
      ) : null}
    </div>
  )
}
