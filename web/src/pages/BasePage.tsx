import { Grid, type GridColumn, type GridRow } from '@datenbank/grid'
import { Link, useNavigate } from '@tanstack/react-router'
import { Plus, Trash2, Users } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { AppShell } from '../components/AppShell'
import type { PaletteCommand } from '../components/CommandPalette'
import { Modal } from '../components/Modal'
import { describe as describeError } from '../lib/api/errors'
import {
  useBases,
  useCreateField,
  useCreateRecords,
  useCreateTable,
  useDeleteRecords,
  useRecords,
  useSession,
  useTable,
  useTables,
  useUpdateRecords,
  useUpdateView,
} from '../lib/api/queries'
import { useI18n } from '../lib/i18n'
import { useBaseRealtime, useTableRealtime } from '../lib/realtime-context'

const FIELD_TYPES = [
  'text',
  'longText',
  'number',
  'checkbox',
  'singleSelect',
  'multiSelect',
  'date',
  'dateTime',
  'email',
  'url',
  'autoNumber',
] as const

export function BasePage({ baseId, tableId }: { baseId: string; tableId?: string }) {
  const { t } = useI18n()
  const { session } = useSession()
  const navigate = useNavigate()

  const workspaceId = session?.workspaces?.[0]?.id
  const bases = useBases(workspaceId)
  const base = bases.data?.find((b) => b.id === baseId)

  useBaseRealtime(baseId)
  const tables = useTables(baseId)
  const activeTableId = tableId ?? tables.data?.[0]?.id

  const presence = useTableRealtime(activeTableId)
  const tableQuery = useTable(activeTableId)
  const recordsQuery = useRecords(activeTableId, { limit: 200, includeCount: true })

  const createTable = useCreateTable(baseId)
  const createField = useCreateField(activeTableId ?? '')
  const createRecords = useCreateRecords(activeTableId ?? '')
  const updateRecords = useUpdateRecords(activeTableId ?? '')
  const deleteRecords = useDeleteRecords(activeTableId ?? '')
  const updateView = useUpdateView(activeTableId ?? '')

  const [selectionState, setSelectionState] = useState<{
    tableId: string | undefined
    ids: Set<string>
  }>({ tableId: activeTableId, ids: new Set() })
  const selectedRows = useMemo(
    () => (selectionState.tableId === activeTableId ? selectionState.ids : new Set<string>()),
    [selectionState, activeTableId],
  )
  const setSelectedRows = useCallback(
    (ids: Set<string>) => setSelectionState({ tableId: activeTableId, ids }),
    [activeTableId],
  )
  const [tableModalOpen, setTableModalOpen] = useState(false)
  const [newTableName, setNewTableName] = useState('')
  const [fieldModalOpen, setFieldModalOpen] = useState(false)
  const [newFieldName, setNewFieldName] = useState('')
  const [newFieldType, setNewFieldType] = useState<(typeof FIELD_TYPES)[number]>('text')
  const [newFieldDesc, setNewFieldDesc] = useState('')
  const [failedEdit, setFailedEdit] = useState<{
    tableId: string
    rowId: string
    columnId: string
    value: unknown
    message: string
  } | null>(null)

  const tableNameId = useId()
  const fieldNameId = useId()
  const fieldTypeId = useId()
  const fieldDescId = useId()

  const activeFailedEdit = failedEdit?.tableId === activeTableId ? failedEdit : null

  useEffect(() => {
    const tableName = tableQuery.data?.name
    const baseName = base?.name
    document.title = [tableName, baseName, t.appName].filter(Boolean).join(' · ')
  }, [tableQuery.data?.name, base?.name, t.appName])

  const activeView = tableQuery.data?.views?.[0]
  const viewConfig = (activeView?.config ?? {}) as {
    columns?: { order?: string[]; hidden?: string[]; sizes?: Record<string, number> }
    sorts?: { fieldId: string; direction: string }[]
  }

  const columns = useMemo<GridColumn[]>(() => {
    const fields = tableQuery.data?.fields ?? []
    const sizes = viewConfig.columns?.sizes ?? {}
    return fields.map((field) => ({
      id: field.id,
      name: field.name,
      type: field.type,
      description: field.description,
      readOnly: field.readOnly,
      isPrimary: field.isPrimary,
      width: sizes[field.id],
      options: (field.options ?? undefined) as Record<string, unknown> | undefined,
    }))
  }, [tableQuery.data?.fields, viewConfig.columns?.sizes])

  const rows = useMemo<GridRow[]>(() => {
    const pages = recordsQuery.data?.pages ?? []
    return pages.flatMap((page) =>
      (page.records ?? []).map((record) => ({
        id: record.id,
        values: record.values ?? {},
      })),
    )
  }, [recordsQuery.data?.pages])

  const totalCount = recordsQuery.data?.pages[0]?.total

  const handleCommitCell = useCallback(
    (rowId: string, columnId: string, value: unknown) => {
      if (!activeTableId) return
      setFailedEdit(null)
      updateRecords.mutate([{ id: rowId, values: { [columnId]: value } }], {
        onError: (err) => {
          setFailedEdit({
            tableId: activeTableId,
            rowId,
            columnId,
            value,
            message: describeError(err),
          })
        },
      })
    },
    [activeTableId, updateRecords],
  )

  const handleAddRow = useCallback(() => {
    if (!activeTableId) return
    createRecords.mutate([{ values: {} }])
  }, [activeTableId, createRecords])

  const handleDeleteSelected = useCallback(() => {
    if (!activeTableId || selectedRows.size === 0) return
    const ids = Array.from(selectedRows)
    deleteRecords.mutate(ids, {
      onSuccess: () => setSelectedRows(new Set()),
    })
  }, [activeTableId, selectedRows, deleteRecords, setSelectedRows])

  const handleColumnResize = useCallback(
    (columnId: string, width: number) => {
      if (!activeView) return
      const nextSizes = { ...(viewConfig.columns?.sizes ?? {}), [columnId]: width }
      updateView.mutate({
        viewId: activeView.id,
        config: {
          ...viewConfig,
          columns: { ...(viewConfig.columns ?? {}), sizes: nextSizes },
        },
      })
    },
    [activeView, viewConfig, updateView],
  )

  const handleCreateTable = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const created = await createTable.mutateAsync({ name: newTableName.trim() })
      setNewTableName('')
      setTableModalOpen(false)
      await navigate({
        to: '/bases/$baseId/tables/$tableId',
        params: { baseId, tableId: created.id },
      })
    } catch {
      // Displayed via mutation error.
    }
  }

  const handleCreateField = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeTableId) return
    try {
      await createField.mutateAsync({
        name: newFieldName.trim(),
        type: newFieldType,
        description: newFieldDesc.trim() || undefined,
      })
      setNewFieldName('')
      setNewFieldDesc('')
      setNewFieldType('text')
      setFieldModalOpen(false)
    } catch {
      // Displayed via mutation error.
    }
  }

  const extraCommands = useMemo<PaletteCommand[]>(
    () => [
      ...(tables.data ?? []).map((tbl) => ({
        id: `table:${tbl.id}`,
        label: tbl.name,
        group: t.tables,
        onSelect: () => {
          void navigate({
            to: '/bases/$baseId/tables/$tableId',
            params: { baseId, tableId: tbl.id },
          })
        },
      })),
      {
        id: 'action:new-table',
        label: t.newTable,
        group: t.tables,
        onSelect: () => setTableModalOpen(true),
      },
      ...(activeTableId
        ? [
            {
              id: 'action:add-record',
              label: t.addRecord,
              group: tableQuery.data?.name ?? t.tables,
              onSelect: handleAddRow,
            },
            {
              id: 'action:add-field',
              label: t.addField,
              group: tableQuery.data?.name ?? t.tables,
              onSelect: () => setFieldModalOpen(true),
            },
          ]
        : []),
    ],
    [tables.data, t, navigate, baseId, activeTableId, tableQuery.data?.name, handleAddRow],
  )

  return (
    <AppShell workspaceId={workspaceId} extraCommands={extraCommands}>
      {/* Table bar */}
      <div className="flex h-10 shrink-0 items-center justify-between gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3">
        <nav aria-label={t.tables} className="flex min-w-0 items-center gap-1 overflow-x-auto">
          {base ? (
            <span className="mr-2 flex shrink-0 items-center gap-1.5 text-xs font-semibold text-[var(--db-text)]">
              <span
                aria-hidden="true"
                className="h-2.5 w-2.5 rounded-sm"
                style={{ backgroundColor: base.color || '#2563eb' }}
              />
              {base.name}
            </span>
          ) : null}

          {(tables.data ?? []).map((tbl) => {
            const active = tbl.id === activeTableId
            return (
              <Link
                key={tbl.id}
                to="/bases/$baseId/tables/$tableId"
                params={{ baseId, tableId: tbl.id }}
                aria-current={active ? 'page' : undefined}
                className={`shrink-0 rounded-md px-3 py-1 text-xs font-medium transition focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
                  active
                    ? 'bg-[var(--db-surface)] text-[var(--db-text)] shadow-xs ring-1 ring-[var(--db-border)]'
                    : 'text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
                }`}
              >
                {tbl.name}
              </Link>
            )
          })}

          <button
            type="button"
            onClick={() => setTableModalOpen(true)}
            aria-label={t.newTable}
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </nav>

        <div className="flex shrink-0 items-center gap-2">
          {selectedRows.size > 0 ? (
            <button
              type="button"
              onClick={handleDeleteSelected}
              disabled={deleteRecords.isPending}
              className="inline-flex min-h-7 items-center gap-1 rounded-md bg-[var(--db-danger-soft)] px-2.5 py-1 text-xs font-medium text-[var(--db-danger)] hover:opacity-90 focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
              {t.deleteSelected} ({selectedRows.size})
            </button>
          ) : null}

          {presence.length > 0 ? (
            <output className="hidden items-center gap-1.5 rounded-full bg-[var(--db-surface)] px-2.5 py-0.5 text-xs text-[var(--db-text-muted)] ring-1 ring-[var(--db-border)] sm:inline-flex">
              <Users aria-hidden="true" className="h-3 w-3" />
              <span className="sr-only">
                {t.viewingNow}: {presence.map((u) => u.name).join(', ')}
              </span>
              <span aria-hidden="true">{presence.length}</span>
            </output>
          ) : null}
        </div>
      </div>

      {/* Optimistic save failure toast banner */}
      {activeFailedEdit ? (
        <div
          role="alert"
          className="flex items-center justify-between gap-3 border-b border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-2 text-xs text-[var(--db-danger)]"
        >
          <span>
            {t.saveFailed}: {activeFailedEdit.message}
          </span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() =>
                handleCommitCell(
                  activeFailedEdit.rowId,
                  activeFailedEdit.columnId,
                  activeFailedEdit.value,
                )
              }
              className="rounded border border-[var(--db-danger)]/40 px-2 py-0.5 font-medium hover:bg-[var(--db-danger)]/10"
            >
              {t.retry}
            </button>
            <button type="button" onClick={() => setFailedEdit(null)} className="underline">
              {t.close}
            </button>
          </div>
        </div>
      ) : null}

      {/* Main Grid Area */}
      <div className="min-h-0 flex-1">
        {tableQuery.isPending || recordsQuery.isPending ? (
          <div className="flex h-full items-center justify-center text-sm text-[var(--db-text-muted)]">
            {t.loading}
          </div>
        ) : tableQuery.error ? (
          <div className="p-6">
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
            >
              {describeError(tableQuery.error)}
            </div>
          </div>
        ) : (
          <Grid
            columns={columns}
            rows={rows}
            totalCount={totalCount}
            selectedRowIds={selectedRows}
            onSelectionChange={setSelectedRows}
            onCommitCell={handleCommitCell}
            onAddRow={handleAddRow}
            onAddColumn={() => setFieldModalOpen(true)}
            onColumnResize={handleColumnResize}
            onLoadMore={() => {
              if (recordsQuery.hasNextPage && !recordsQuery.isFetchingNextPage) {
                void recordsQuery.fetchNextPage()
              }
            }}
            hasMore={Boolean(recordsQuery.hasNextPage)}
            loadingMore={recordsQuery.isFetchingNextPage}
            ariaLabel={tableQuery.data?.name ?? t.tables}
            emptyMessage={t.noRecords}
            addRowLabel={t.addRecord}
            addColumnLabel={t.addField}
          />
        )}
      </div>

      {/* Create table modal */}
      <Modal
        open={tableModalOpen}
        onClose={() => setTableModalOpen(false)}
        title={t.createTableTitle}
        closeLabel={t.close}
      >
        <form onSubmit={handleCreateTable} className="space-y-4">
          {createTable.error ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              {describeError(createTable.error)}
            </div>
          ) : null}

          <div>
            <label htmlFor={tableNameId} className="mb-1.5 block text-sm font-medium">
              {t.tableName}
            </label>
            <input
              id={tableNameId}
              type="text"
              required
              maxLength={120}
              value={newTableName}
              onChange={(e) => setNewTableName(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setTableModalOpen(false)}
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium hover:bg-[var(--db-surface-hover)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createTable.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] disabled:opacity-60"
            >
              {t.create}
            </button>
          </div>
        </form>
      </Modal>

      {/* Add field modal */}
      <Modal
        open={fieldModalOpen}
        onClose={() => setFieldModalOpen(false)}
        title={t.createFieldTitle}
        closeLabel={t.close}
      >
        <form onSubmit={handleCreateField} className="space-y-4">
          {createField.error ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              {describeError(createField.error)}
            </div>
          ) : null}

          <div>
            <label htmlFor={fieldNameId} className="mb-1.5 block text-sm font-medium">
              {t.fieldName}
            </label>
            <input
              id={fieldNameId}
              type="text"
              required
              maxLength={120}
              value={newFieldName}
              onChange={(e) => setNewFieldName(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div>
            <label htmlFor={fieldTypeId} className="mb-1.5 block text-sm font-medium">
              {t.fieldType}
            </label>
            <select
              id={fieldTypeId}
              value={newFieldType}
              onChange={(e) => setNewFieldType(e.target.value as (typeof FIELD_TYPES)[number])}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              {FIELD_TYPES.map((type) => (
                <option key={type} value={type}>
                  {type}
                </option>
              ))}
            </select>
          </div>

          <div>
            <label htmlFor={fieldDescId} className="mb-1.5 block text-sm font-medium">
              {t.fieldDescription}
            </label>
            <input
              id={fieldDescId}
              type="text"
              maxLength={2000}
              value={newFieldDesc}
              onChange={(e) => setNewFieldDesc(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setFieldModalOpen(false)}
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium hover:bg-[var(--db-surface-hover)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createField.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] disabled:opacity-60"
            >
              {t.create}
            </button>
          </div>
        </form>
      </Modal>
    </AppShell>
  )
}
