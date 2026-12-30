import { Link, useNavigate } from '@tanstack/react-router'
import { ChevronDown, Eye, Plus, Shield, Table2 } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import { PersonalHiddenNotice } from '../../components/PersonalHiddenNotice'
import { PgAccessButton } from '../../components/pgaccess/PgAccessButton'
import { ShellMenu } from '../../components/ShellMenu'
import { SqlAccessButton } from '../../components/SqlAccess'
import { TableActions } from '../../components/TableActions'
import { TimeSeriesHint } from '../../components/TimeSeriesHint'
import type { Base, Table, TableSummary } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'
import { initials } from '../../lib/initials'
import { lazyDialog } from '../../lib/lazyDialog'
import type { Permissions } from '../../lib/permissions'
import { selectColorFor } from '../../lib/selectColors'
import { useMediaQuery } from '../../lib/useMediaQuery'

const PermissionsModal = lazyDialog(() =>
  import('../../components/PermissionsModal').then((m) => m.PermissionsModal),
)
const PersonalDataModal = lazyDialog(() =>
  import('../../components/PersonalDataModal').then((m) => m.PersonalDataModal),
)

// Loaded on demand: the first load of a base has a budget.
const SuggestionsBadge = lazy(() => import('../../components/SuggestionsBadge'))
const PagesMenu = lazy(() => import('./PagesSidebar').then((m) => ({ default: m.PagesMenu })))

const iconButton =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/** Who else has the table open, as stacked initials. */
function Presence({ users }: { users: readonly { id: string; name: string }[] }) {
  const { t } = useI18n()
  if (users.length === 0) return null
  return (
    <output aria-label={t.viewingNow} className="flex items-center -space-x-1.5">
      {users.slice(0, 5).map((user, index) => (
        <span
          key={user.id}
          role="img"
          aria-label={user.name}
          title={user.name}
          className="flex size-7 items-center justify-center rounded-full border-2 border-[var(--db-surface-subtle)] text-[10px] font-semibold text-white"
          style={{ backgroundColor: selectColorFor(index) }}
        >
          {initials(user.name)}
        </span>
      ))}
      {users.length > 5 ? (
        <span
          className="flex size-7 items-center justify-center rounded-full border-2 border-[var(--db-surface-subtle)] bg-[var(--db-surface-muted)] text-[10px] text-[var(--db-text)]"
          title={users
            .slice(5)
            .map(({ name }) => name)
            .join(', ')}
        >
          +{users.length - 5}
        </span>
      ) : null}
    </output>
  )
}

/** The base, its tables as tabs, and what the person may do with the base and the open table. */
export function TableTabBar({
  baseId,
  base,
  tables,
  activeTableId,
  table,
  permissions,
  canEditSchema,
  presence,
  tableIsEmpty,
  actions,
  onNewTable,
}: {
  baseId: string
  base?: Base
  tables?: readonly TableSummary[] | null
  activeTableId?: string
  /** The open table, once loaded. */
  table?: Table
  permissions: Permissions
  canEditSchema: boolean
  presence: readonly { id: string; name: string }[]
  /** The table has no records and no view narrows it, which is when a time series is offered. */
  tableIsEmpty: boolean
  actions: {
    pending: boolean
    onRename: (name: string) => Promise<void>
    onDuplicate: (name: string | undefined, includeRecords: boolean) => Promise<void>
    onTrash: () => Promise<void>
  }
  onNewTable: () => void
}) {
  const { t } = useI18n()
  const [permissionsOpen, setPermissionsOpen] = useState(false)
  const [personalOpen, setPersonalOpen] = useState(false)
  const canManageMembers = permissions.can('members.manage')
  // Below this the buttons of the right side leave no room for a row of tabs.
  const tabsFit = useMediaQuery('(min-width: 1024px)')
  const navigate = useNavigate()
  // Presence includes this account when it has the table open in another tab or device.
  const others = presence
  const activeTable = (tables ?? []).find((tbl) => tbl.id === activeTableId)
  return (
    <div className="flex min-h-10 shrink-0 flex-wrap items-stretch justify-between gap-x-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 lg:h-10 lg:flex-nowrap">
      <nav
        aria-label={t.tables}
        className="flex min-w-0 items-stretch gap-0.5 max-md:flex-1 md:max-lg:shrink-0 lg:overflow-x-auto"
      >
        {base ? (
          <Link
            to="/bases/$baseId"
            params={{ baseId }}
            title={t.baseOverviewTitle}
            className="mr-2 flex min-w-0 items-center max-md:py-1 md:shrink-0 gap-2 rounded-md pr-2 border-r border-[var(--db-border-subtle)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
          >
            <span
              aria-hidden="true"
              className="flex h-5 w-5 items-center justify-center rounded-md text-[11px] font-semibold text-white shadow-2xs"
              style={{ backgroundColor: base.color || '#2457e6' }}
            >
              {base.icon || base.name.slice(0, 1).toUpperCase()}
            </span>
            <span className="max-w-36 truncate text-xs font-semibold text-[var(--db-text)] max-md:max-w-none">
              {base.name}
            </span>
          </Link>
        ) : null}

        {!tabsFit && (tables ?? []).length > 0 ? (
          <div className="flex shrink-0 items-center">
            <ShellMenu
              align="start"
              trigger={
                <>
                  <Table2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                  <span className="max-w-32 truncate">{activeTable?.name ?? t.tables}</span>
                  <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                </>
              }
              triggerProps={{
                'aria-label': `${t.tablePicker}${activeTable ? `: ${activeTable.name}` : ''}`,
                className:
                  'inline-flex min-h-11 items-center gap-1.5 rounded-md px-2 text-xs font-medium md:min-h-8 text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]',
              }}
              sections={[
                {
                  id: 'tables',
                  label: t.tables,
                  items: (tables ?? []).map((tbl) => ({
                    id: tbl.id,
                    label: tbl.name,
                    radio: true,
                    checked: tbl.id === activeTableId,
                    onSelect: () => {
                      void navigate({
                        to: '/bases/$baseId/tables/$tableId',
                        params: { baseId, tableId: tbl.id },
                      })
                    },
                  })),
                },
              ]}
            />
          </div>
        ) : null}

        {(tabsFit ? (tables ?? []) : []).map((tbl) => {
          const active = tbl.id === activeTableId
          return (
            <Link
              key={tbl.id}
              to="/bases/$baseId/tables/$tableId"
              params={{ baseId, tableId: tbl.id }}
              aria-current={active ? 'page' : undefined}
              className={`db-table-tab inline-flex shrink-0 items-center px-3 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)] ${
                active
                  ? 'bg-[var(--db-surface)] text-[var(--db-text)]'
                  : 'text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
              }`}
            >
              {tbl.name}
            </Link>
          )
        })}

        <div className="flex items-center pl-1">
          {canEditSchema ? (
            <button
              type="button"
              onClick={onNewTable}
              aria-label={t.newTable}
              title={t.newTable}
              className={`${iconButton} max-md:h-11 max-md:w-11`}
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          ) : null}
        </div>
      </nav>

      <div className="flex shrink-0 items-center md:mr-auto">
        <Suspense>
          <PagesMenu baseId={baseId} canWrite={permissions.can('page.write')} />
        </Suspense>
      </div>

      <div className="flex min-w-0 flex-wrap items-center gap-2 max-md:w-full max-md:pb-1 md:max-lg:ml-auto md:max-lg:min-h-10 lg:shrink-0 lg:flex-nowrap">
        {permissions.readOnly ? (
          <span
            title={t.readOnlyHint}
            className="inline-flex items-center gap-1 rounded-full bg-[var(--db-surface-muted)] px-2.5 py-1 text-[11px] font-medium text-[var(--db-text-muted)]"
          >
            <Eye aria-hidden="true" className="h-3 w-3" />
            {permissions.can('comments.write') ? t.commentOnlyBadge : t.readOnlyBadge}
          </span>
        ) : null}
        {canManageMembers ? (
          <>
            <button
              type="button"
              onClick={() => setPermissionsOpen(true)}
              aria-label={t.permissions}
              title={t.permissions}
              className={iconButton}
            >
              <Shield aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
            <PermissionsModal
              open={permissionsOpen}
              onClose={() => setPermissionsOpen(false)}
              baseId={baseId}
              baseName={base?.name ?? ''}
            />
            <button
              type="button"
              onClick={() => setPersonalOpen(true)}
              className="shrink-0 rounded-md px-2 py-1 text-xs text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.personalDataButton}
            </button>
            <PersonalDataModal
              open={personalOpen}
              onClose={() => setPersonalOpen(false)}
              baseId={baseId}
              baseName={base?.name ?? ''}
            />
          </>
        ) : null}
        {permissions.can('security.manage') ? (
          <SqlAccessButton baseId={baseId} baseName={base?.name ?? ''} />
        ) : null}
        {permissions.can('pgconn.own') ? (
          <PgAccessButton baseId={baseId} baseName={base?.name ?? ''} />
        ) : null}
        {canEditSchema || permissions.can('automations.manage') ? (
          <Suspense>
            <SuggestionsBadge baseId={baseId} />
          </Suspense>
        ) : null}
        <PersonalHiddenNotice count={table?.hiddenPersonalFields} />
        {activeTableId && table && canEditSchema ? (
          <>
            <TimeSeriesHint
              tableId={activeTableId}
              name={table.name}
              fieldTypes={(table.fields ?? []).map((f) => f.type)}
              standard={table.storage.kind === 'standard'}
              empty={tableIsEmpty}
            />
            <TableActions
              tableId={activeTableId}
              name={table.name}
              baseId={table.baseId}
              storageKind={table.storage.kind}
              pending={actions.pending}
              onRename={actions.onRename}
              onDuplicate={actions.onDuplicate}
              onTrash={actions.onTrash}
            />
          </>
        ) : null}
        <Presence users={others} />
      </div>
    </div>
  )
}
