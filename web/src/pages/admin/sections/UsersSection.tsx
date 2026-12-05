import { Users } from 'lucide-react'
import { useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type UserAction,
  type UserEntry,
  useAdminUsers,
  useUserAction,
} from '../../../lib/api/admin'
import { fill, useI18n } from '../../../lib/i18n'
import { useDebouncedValue } from '../../../lib/useDebouncedValue'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote, inputClass, Pager } from '../shared'

function Badge({ children, tone }: { children: string; tone?: 'danger' }) {
  return (
    <span
      className={`rounded-full border px-2 py-0.5 text-[11px] font-medium ${
        tone === 'danger'
          ? 'border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] text-[var(--db-danger)]'
          : 'border-[var(--db-border)] bg-[var(--db-bg)] text-[var(--db-text-muted)]'
      }`}
    >
      {children}
    </span>
  )
}

/** Accounts: who they are, where they belong, and what an admin may do about them. */
export function UsersSection() {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const term = useDebouncedValue(search.trim(), 250)
  const users = useAdminUsers(term, offset)
  const act = useUserAction()
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

  const run = (action: UserAction, done: string) => {
    act.mutate(action, { onSuccess: () => notify(done) })
  }
  const items = users.data?.items ?? []

  const rowActions = (u: UserEntry) => {
    const button = (label: string, action: UserAction, done: string, confirmText?: string) => (
      <button
        key={action.kind}
        type="button"
        className={buttonClass}
        disabled={act.isPending}
        aria-label={`${label}: ${u.name}`}
        onClick={() => {
          if (confirmText && !window.confirm(confirmText)) return
          run(action, done)
        }}
      >
        {label}
      </button>
    )
    return (
      <div className="flex flex-wrap gap-1.5">
        {button(
          u.isAdmin ? t.adminRevokeAdmin : t.adminGrantAdmin,
          { kind: u.isAdmin ? 'revokeAdmin' : 'grantAdmin', id: u.id },
          t.adminSaved,
        )}
        {u.disabled
          ? button(t.adminEnable, { kind: 'enable', id: u.id }, t.adminSaved)
          : button(
              t.adminDisable,
              { kind: 'disable', id: u.id },
              t.adminSaved,
              fill(t.adminDisableConfirm, { name: u.name }),
            )}
        {u.twoFactor
          ? button(
              t.adminResetFactors,
              { kind: 'resetFactors', id: u.id },
              t.adminSaved,
              fill(t.adminResetFactorsConfirm, { name: u.name }),
            )
          : null}
        {u.disabled
          ? null
          : button(
              t.adminSendReset,
              { kind: 'sendPasswordReset', id: u.id, lang: locale },
              fill(t.adminResetSent, { email: u.email }),
            )}
      </div>
    )
  }

  return (
    <div className="space-y-4">
      <div>
        <label htmlFor="admin-user-search" className="mb-1 block text-sm font-medium">
          {t.adminUsersSearch}
        </label>
        <input
          id="admin-user-search"
          type="search"
          value={search}
          placeholder={t.adminUsersSearchPlaceholder}
          onChange={(e) => {
            setSearch(e.target.value)
            setOffset(0)
          }}
          className={`${inputClass} w-full max-w-sm`}
        />
      </div>

      <ErrorNote
        error={users.error ?? act.error}
        onRetry={() => {
          if (act.variables) run(act.variables, t.adminSaved)
        }}
      />

      {users.isPending ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : items.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.adminUsersNone}</p>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">{t.adminSectionUsers}</caption>
            <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
              <tr>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t.name}
                </th>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t.adminUserWorkspaces}
                </th>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t.adminUserLastSignIn}
                </th>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t.adminUserActions}
                </th>
              </tr>
            </thead>
            <tbody>
              {items.map((u) => (
                <tr key={u.id} className="border-t border-[var(--db-border-subtle)] align-top">
                  <td className="px-3 py-2">
                    <div className="font-medium">{u.name}</div>
                    <div className="text-xs text-[var(--db-text-muted)]">{u.email}</div>
                    <div className="mt-1 flex flex-wrap gap-1">
                      {u.isAdmin ? <Badge>{t.adminBadgeAdmin}</Badge> : null}
                      {u.disabled ? <Badge tone="danger">{t.adminBadgeDisabled}</Badge> : null}
                      {u.twoFactor ? <Badge>{t.adminBadgeTwoFactor}</Badge> : null}
                    </div>
                  </td>
                  <td className="px-3 py-2 text-xs text-[var(--db-text-muted)]">
                    {(u.workspaces ?? []).length === 0
                      ? '—'
                      : (u.workspaces ?? []).map((w) => `${w.name} (${w.role})`).join(', ')}
                  </td>
                  <td className="px-3 py-2 text-xs whitespace-nowrap text-[var(--db-text-muted)]">
                    {u.lastSignIn ? when.format(new Date(u.lastSignIn)) : t.adminUserNever}
                  </td>
                  <td className="px-3 py-2">{rowActions(u)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Pager offset={offset} total={users.data?.total ?? 0} onChange={setOffset} />
    </div>
  )
}

export const section: AdminSection = {
  id: 'users',
  label: 'adminSectionUsers',
  icon: Users,
  order: 10,
  Component: UsersSection,
}
