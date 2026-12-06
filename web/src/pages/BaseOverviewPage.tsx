import { Link, useNavigate } from '@tanstack/react-router'
import {
  ArrowDown,
  ArrowUp,
  Camera,
  LockKeyhole,
  Plus,
  RotateCcw,
  Table2,
  Trash2,
  UserRound,
  Webhook,
  Workflow,
} from 'lucide-react'
import { useEffect, useId, useMemo, useState } from 'react'
import { AppShell } from '../components/AppShell'
import { AutomationsModal } from '../components/AutomationsModal'
import { BaseTemplateMenu } from '../components/BaseTemplateMenu'
import type { PaletteCommand } from '../components/CommandPalette'
import { SnapshotsModal } from '../components/SnapshotsModal' // #84
import { TableActions } from '../components/TableActions'
import { TableCreateDialog } from '../components/TableCreateDialog'
import { TableHealthPanel } from '../components/TableHealthPanel' // M7-D01
import { useToast } from '../components/Toast'
import { trashKindLabel } from '../components/TrashModal'
import { viewKindIcon } from '../components/ViewSwitcher'
import { WebhooksModal } from '../components/WebhooksModal'
import { describe as describeError } from '../lib/api/errors'
import {
  type NewTableStorage,
  type Table,
  type TableOverview,
  type TableSummary,
  useBaseOverview,
  useCreateTable,
  useExportTemplate,
  useManageTables,
  usePurgeTrash,
  useRestoreTrash,
  useSession,
} from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { usePermissionsIn } from '../lib/permissions'
import { useBaseRealtime } from '../lib/realtime-context'

const actionButton =
  'inline-flex min-h-7 items-center gap-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const iconButton =
  'inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const newTableButton =
  'inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3.5 py-2 text-sm font-medium text-[var(--db-accent-text)] shadow-xs transition hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * The overview of a base: its tables with their views, and what of it is in
 * the trash. A table opens by its name or by one of its views; the actions
 * next to it rename, copy, move or trash it. What was trashed comes back here.
 */
export function BaseOverviewPage({
  baseId,
  automationId,
}: {
  baseId: string
  /** An automation to open, as a notification link asks. */
  automationId?: string
}) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const navigate = useNavigate()
  const workspaceId = session?.workspaces?.[0]?.id

  useBaseRealtime(baseId)
  const overview = useBaseOverview(baseId)
  const createTable = useCreateTable(baseId)
  const exportTemplate = useExportTemplate()
  const manageTables = useManageTables(baseId)
  const restore = useRestoreTrash(overview.data?.base.workspaceId)
  const purge = usePurgeTrash(overview.data?.base.workspaceId)
  const [createOpen, setCreateOpen] = useState(false)
  const [webhooksOpen, setWebhooksOpen] = useState(false)
  const [snapshotsOpen, setSnapshotsOpen] = useState(false) // #84
  const [automationsOpen, setAutomationsOpen] = useState(automationId !== undefined)
  useEffect(() => {
    if (automationId) setAutomationsOpen(true)
  }, [automationId])
  const permissions = usePermissionsIn(overview.data?.base.workspaceId, overview.data?.base)

  const base = overview.data?.base
  const tables = overview.data?.tables ?? []
  const trash = overview.data?.trash ?? []
  const tablesId = useId()
  const trashId = useId()

  useEffect(() => {
    document.title = [base?.name, t.baseOverviewTitle, t.appName].filter(Boolean).join(' · ')
  }, [base?.name, t.baseOverviewTitle, t.appName])

  const openTable = (tableId: string) =>
    navigate({ to: '/bases/$baseId/tables/$tableId', params: { baseId, tableId } })

  const extraCommands = useMemo<PaletteCommand[]>(
    () => [
      ...tables.map((table) => ({
        id: `table:${table.id}`,
        label: table.name,
        group: t.tables,
        onSelect: () => {
          void navigate({
            to: '/bases/$baseId/tables/$tableId',
            params: { baseId, tableId: table.id },
          })
        },
      })),
      {
        id: 'action:new-table',
        label: t.newTable,
        group: t.tables,
        onSelect: () => setCreateOpen(true),
      },
    ],
    [tables, t, baseId, navigate],
  )

  const handleCreate = async (name: string, storage?: NewTableStorage) => {
    try {
      const created: TableSummary = await createTable.mutateAsync({ name, storage })
      setCreateOpen(false)
      notify(t.tableCreated)
      await openTable(created.id)
    } catch {
      // Said in the dialog.
    }
  }

  const actionsFor = (table: TableOverview) => ({
    onRename: async (name: string) => {
      await manageTables.mutateAsync({ kind: 'rename', tableId: table.id, name })
      notify(t.tableRenamed)
    },
    onDuplicate: async (name: string | undefined, includeRecords: boolean) => {
      const copy: Table | undefined = await manageTables.mutateAsync({
        kind: 'duplicate',
        tableId: table.id,
        name,
        includeRecords,
      })
      notify(t.tableDuplicated)
      if (copy) await openTable(copy.id)
    },
    onTrash: async () => {
      await manageTables.mutateAsync({ kind: 'trash', tableId: table.id })
      notify(t.tableTrashed, 'info')
    },
  })

  const move = (table: TableOverview, offset: -1 | 1) => {
    const ids = tables.map(({ id }) => id)
    const index = ids.indexOf(table.id)
    const adjacent = ids[index + offset]
    if (index < 0 || !adjacent) return
    ids[index] = adjacent
    ids[index + offset] = table.id
    manageTables
      .mutateAsync({ kind: 'reorder', ids })
      .catch((error: unknown) => notify(describeError(error), 'error'))
  }

  const trashError = restore.error ?? purge.error
  const pending = manageTables.isPending
  const createdAt = (iso: string) =>
    new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
      new Date(iso),
    )

  return (
    <AppShell workspaceId={workspaceId} extraCommands={extraCommands}>
      <div className="mx-auto w-full max-w-5xl flex-1 overflow-y-auto px-6 py-8">
        <div className="mb-6 flex flex-wrap items-end justify-between gap-4 border-b border-[var(--db-border-subtle)] pb-5">
          <div>
            <p className="mb-1 text-xs font-medium text-[var(--db-text-muted)]">
              {t.baseOverviewTitle}
            </p>
            <div className="flex items-center gap-2.5">
              {base ? (
                <span
                  aria-hidden="true"
                  className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl text-lg font-semibold text-white shadow-xs"
                  style={{ backgroundColor: base.color || '#2457e6' }}
                >
                  {base.icon || base.name.slice(0, 2).toUpperCase()}
                </span>
              ) : null}
              <h1 className="text-2xl font-semibold tracking-tight">{base?.name ?? t.loading}</h1>
              {overview.data ? (
                <span className="rounded-full bg-[var(--db-surface-muted)] px-2.5 py-0.5 text-xs font-medium tabular-nums text-[var(--db-text-muted)]">
                  {fill(t.tablesCount, { count: tables.length })}
                </span>
              ) : null}
            </div>
          </div>

          <div className="flex items-center gap-2">
            {base ? (
              <BaseTemplateMenu
                name={base.name}
                pending={exportTemplate.isPending}
                onExport={async (includeRecords) => {
                  await exportTemplate.mutateAsync({ baseId, includeRecords })
                  notify(t.templateExported)
                }}
              />
            ) : null}
            {base && permissions.can('automations.manage') ? (
              <button
                type="button"
                onClick={() => setAutomationsOpen(true)}
                className="inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Workflow size={16} aria-hidden="true" />
                {t.automations}
              </button>
            ) : null}
            {base && permissions.can('webhooks.manage') ? (
              <button
                type="button"
                onClick={() => setWebhooksOpen(true)}
                className="inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Webhook size={16} aria-hidden="true" />
                {t.webhooks}
              </button>
            ) : null}
            {base && permissions.can('snapshots.manage') ? (
              <button
                type="button"
                onClick={() => setSnapshotsOpen(true)}
                className="inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Camera size={16} aria-hidden="true" />
                {t.snapshots}
              </button>
            ) : null}
            <button type="button" onClick={() => setCreateOpen(true)} className={newTableButton}>
              <Plus aria-hidden="true" className="h-4 w-4" />
              {t.newTable}
            </button>
          </div>
        </div>

        {overview.isPending ? (
          <output className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3" aria-busy="true">
            <span className="sr-only">{t.loading}</span>
            {[0, 1, 2].map((index) => (
              <div
                key={index}
                className="flex items-center gap-3.5 rounded-xl border border-[var(--db-border-subtle)] bg-[var(--db-surface)] p-4"
              >
                <div className="h-10 w-10 shrink-0 rounded-xl bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
                <div className="flex-1 space-y-2">
                  <div className="h-3.5 w-2/3 rounded bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
                  <div className="h-3 w-1/3 rounded bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
                </div>
              </div>
            ))}
          </output>
        ) : overview.error ? (
          <div
            role="alert"
            className="rounded-xl border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
          >
            {describeError(overview.error)}
          </div>
        ) : tables.length === 0 ? (
          <div className="flex flex-col items-center rounded-2xl border border-dashed border-[var(--db-border)] bg-[var(--db-surface)] px-6 py-14 text-center">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--db-accent-soft)] text-[var(--db-accent)]">
              <Table2 aria-hidden="true" className="h-6 w-6" />
            </div>
            <p className="mb-5 max-w-sm text-sm text-[var(--db-text-muted)]">{t.noTablesInBase}</p>
            <button type="button" onClick={() => setCreateOpen(true)} className={newTableButton}>
              <Plus aria-hidden="true" className="h-4 w-4" />
              {t.newTable}
            </button>
          </div>
        ) : (
          <section aria-labelledby={tablesId}>
            <h2 id={tablesId} className="mb-3 text-sm font-semibold text-[var(--db-text)]">
              {t.tables}
            </h2>
            <ul className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
              {tables.map((table, index) => (
                <li
                  key={table.id}
                  className="group flex flex-col rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-4 shadow-2xs transition hover:border-[var(--db-accent)]/60 hover:shadow-sm"
                >
                  <div className="flex items-start justify-between gap-2">
                    <Link
                      to="/bases/$baseId/tables/$tableId"
                      params={{ baseId, tableId: table.id }}
                      aria-label={fill(t.openTable, { name: table.name })}
                      className="flex min-w-0 flex-1 items-center gap-2.5 rounded-lg text-left focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--db-accent)]"
                    >
                      <span
                        aria-hidden="true"
                        className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[var(--db-accent-soft)] text-[var(--db-accent)]"
                      >
                        <Table2 className="h-4 w-4" />
                      </span>
                      <span className="truncate text-sm font-semibold text-[var(--db-text)] group-hover:text-[var(--db-accent)]">
                        {table.name}
                      </span>
                    </Link>
                    <div className="flex shrink-0 items-center">
                      <button
                        type="button"
                        aria-label={t.tableMoveUp}
                        title={t.tableMoveUp}
                        disabled={index === 0 || pending}
                        onClick={() => move(table, -1)}
                        className={iconButton}
                      >
                        <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        aria-label={t.tableMoveDown}
                        title={t.tableMoveDown}
                        disabled={index === tables.length - 1 || pending}
                        onClick={() => move(table, 1)}
                        className={iconButton}
                      >
                        <ArrowDown aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                      <TableActions
                        layout="buttons"
                        tableId={table.id}
                        name={table.name}
                        pending={pending}
                        {...actionsFor(table)}
                      />
                    </div>
                  </div>

                  <p className="mt-2 text-xs text-[var(--db-text-muted)]">
                    {fill(t.tableViewsCount, { count: (table.views ?? []).length })}
                  </p>
                  <ul className="mt-2 flex flex-wrap gap-1.5">
                    {(table.views ?? []).map((view) => {
                      const KindIcon = viewKindIcon(view.kind)
                      // A personal or locked view says so in its name, for a
                      // screen reader; the icons only show it.
                      const marks = [
                        view.personal ? t.viewIsPersonal : '',
                        view.locked ? t.viewLocked : '',
                      ].filter(Boolean)
                      return (
                        <li key={view.id}>
                          <Link
                            to="/bases/$baseId/tables/$tableId/views/$viewId"
                            params={{ baseId, tableId: table.id, viewId: view.id }}
                            aria-label={
                              marks.length ? `${view.name} (${marks.join(', ')})` : view.name
                            }
                            className="inline-flex max-w-56 items-center gap-1 rounded-md bg-[var(--db-surface-muted)] px-2 py-1 text-xs text-[var(--db-text)] transition-colors hover:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                          >
                            <KindIcon
                              size={12}
                              aria-hidden="true"
                              className="shrink-0 text-[var(--db-accent)]"
                            />
                            <span className="truncate">{view.name}</span>
                            {view.personal ? (
                              <UserRound
                                size={11}
                                aria-hidden="true"
                                className="shrink-0 text-[var(--db-text-muted)]"
                              />
                            ) : null}
                            {view.locked ? (
                              <LockKeyhole
                                size={11}
                                aria-hidden="true"
                                className="shrink-0 text-[var(--db-text-muted)]"
                              />
                            ) : null}
                          </Link>
                        </li>
                      )
                    })}
                  </ul>
                </li>
              ))}
            </ul>
          </section>
        )}

        {overview.data && tables.length > 0 ? (
          <TableHealthPanel baseId={baseId} canChange={permissions.can('schema.edit')} /> // M7-D01
        ) : null}

        {overview.data && trash.length > 0 ? (
          <section aria-labelledby={trashId} className="mt-8">
            <h2 id={trashId} className="mb-3 text-sm font-semibold text-[var(--db-text)]">
              {t.baseTrashTitle}
            </h2>
            {trashError ? (
              <div
                role="alert"
                className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
              >
                {describeError(trashError)}
              </div>
            ) : null}
            <ul className="divide-y divide-[var(--db-border-subtle)] rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)]">
              {trash.map((item) => (
                <li
                  key={item.id}
                  className="flex items-center justify-between gap-3 px-3.5 py-2.5 transition-colors hover:bg-[var(--db-surface-hover)]"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="rounded-md bg-[var(--db-surface-muted)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--db-text-muted)]">
                        {trashKindLabel(item.kind, t)}
                      </span>
                      <span className="truncate text-sm font-medium">{item.label}</span>
                    </div>
                    <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
                      {createdAt(item.deletedAt)}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    {permissions.can('trash.restore') ? (
                      <button
                        type="button"
                        disabled={restore.isPending || purge.isPending}
                        onClick={() =>
                          restore.mutate(item.id, {
                            onSuccess: () => notify(t.restoredFromTrash),
                          })
                        }
                        className={actionButton}
                      >
                        <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
                        {t.restore}
                      </button>
                    ) : null}
                    {permissions.can('trash.purge') ? (
                      <button
                        type="button"
                        disabled={restore.isPending || purge.isPending}
                        onClick={() =>
                          purge.mutate(item.id, {
                            onSuccess: () => notify(t.purgedFromTrash, 'info'),
                          })
                        }
                        aria-label={`${t.purge} ${item.label}`}
                        className="inline-flex min-h-7 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-[var(--db-danger)] transition-colors hover:bg-[var(--db-danger-soft)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)] disabled:opacity-40"
                      >
                        <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                      </button>
                    ) : null}
                  </div>
                </li>
              ))}
            </ul>
          </section>
        ) : null}
      </div>

      {automationsOpen && base ? (
        <AutomationsModal
          open
          onClose={() => {
            setAutomationsOpen(false)
            if (automationId)
              void navigate({ to: '/bases/$baseId', params: { baseId }, search: {} })
          }}
          baseId={baseId}
          workspaceId={base.workspaceId}
          tables={tables}
          focusId={automationId}
        />
      ) : null}
      {snapshotsOpen && base ? (
        <SnapshotsModal
          open
          onClose={() => setSnapshotsOpen(false)}
          baseId={baseId}
          baseName={base.name}
          workspaceId={base.workspaceId}
          onOpenBase={(id) => {
            // The new base opens in this same page, which keeps its state.
            setSnapshotsOpen(false)
            void navigate({ to: '/bases/$baseId', params: { baseId: id }, search: {} })
          }}
        />
      ) : null}
      {webhooksOpen ? (
        <WebhooksModal
          open
          onClose={() => setWebhooksOpen(false)}
          baseId={baseId}
          tables={tables}
        />
      ) : null}
      <TableCreateDialog
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        pending={createTable.isPending}
        error={createTable.error ? describeError(createTable.error) : undefined}
        onCreate={handleCreate}
      />
    </AppShell>
  )
}
