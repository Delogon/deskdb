import {
  createCellRegistry,
  defaultCellRegistry,
  Grid,
  type GridColumn,
  type GridRow,
} from '@datenbank/grid'
import { Link, useNavigate } from '@tanstack/react-router'
import { Columns3, Plus, Table2, Trash2, Users } from 'lucide-react'
import { lazy, Suspense, useCallback, useEffect, useId, useMemo, useState } from 'react'
import { AppShell } from '../components/AppShell'
import type { PaletteCommand } from '../components/CommandPalette'
import { Modal } from '../components/Modal'
import { useToast } from '../components/Toast'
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
  useWorkspaceMembers,
} from '../lib/api/queries'
import { type Messages, useI18n } from '../lib/i18n'
import { useBaseRealtime, useTableRealtime } from '../lib/realtime-context'

const LazyRichTextEditor = lazy(() =>
  import('../components/RichTextEditor').then((m) => ({ default: m.RichTextEditor })),
)

const FIELD_TYPES = [
  'text',
  'longText',
  'number',
  'rating',
  'checkbox',
  'singleSelect',
  'multiSelect',
  'date',
  'dateTime',
  'email',
  'url',
  'phone',
  'collaborator',
  'autoNumber',
  'createdTime',
  'lastModifiedTime',
  'createdBy',
  'lastModifiedBy',
] as const

type FieldType = (typeof FIELD_TYPES)[number]

function fieldTypeLabel(type: FieldType, t: Messages): string {
  switch (type) {
    case 'text':
      return t.fieldTypeText
    case 'longText':
      return t.fieldTypeLongText
    case 'number':
      return t.fieldTypeNumber
    case 'rating':
      return t.fieldTypeRating
    case 'checkbox':
      return t.fieldTypeCheckbox
    case 'singleSelect':
      return t.fieldTypeSingleSelect
    case 'multiSelect':
      return t.fieldTypeMultiSelect
    case 'date':
      return t.fieldTypeDate
    case 'dateTime':
      return t.fieldTypeDateTime
    case 'email':
      return t.fieldTypeEmail
    case 'url':
      return t.fieldTypeUrl
    case 'phone':
      return t.fieldTypePhone
    case 'collaborator':
      return t.fieldTypeCollaborator
    case 'autoNumber':
      return t.fieldTypeAutoNumber
    case 'createdTime':
      return t.fieldTypeCreatedTime
    case 'lastModifiedTime':
      return t.fieldTypeLastModifiedTime
    case 'createdBy':
      return t.fieldTypeCreatedBy
    case 'lastModifiedBy':
      return t.fieldTypeLastModifiedBy
  }
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (target.isContentEditable) return true
  if (target.closest('dialog[open]')) return true
  return false
}

export function BasePage({ baseId, tableId }: { baseId: string; tableId?: string }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const navigate = useNavigate()

  const workspaceId = session?.workspaces?.[0]?.id
  const bases = useBases(workspaceId)
  const membersQuery = useWorkspaceMembers(workspaceId)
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
  const [newFieldType, setNewFieldType] = useState<FieldType>('text')
  const [newFieldDesc, setNewFieldDesc] = useState('')
  const [newFieldRichText, setNewFieldRichText] = useState(false)
  const [newFieldRatingMax, setNewFieldRatingMax] = useState(5)
  const [newFieldRatingIcon, setNewFieldRatingIcon] = useState('star')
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
  const fieldRatingMaxId = useId()
  const fieldRatingIconId = useId()

  const cellRegistry = useMemo(() => {
    const baseLongText = defaultCellRegistry.longText
    if (!baseLongText) return defaultCellRegistry
    return createCellRegistry({
      longText: {
        ...baseLongText,
        render: baseLongText.render,
        editor: (ctx) => {
          if (ctx.column.options?.richText === true) {
            const initial =
              ctx.initialInput !== undefined
                ? ctx.initialInput
                : ctx.value == null
                  ? ''
                  : String(ctx.value)
            return (
              <div className="absolute left-0 top-0 z-40 w-96 max-w-[90vw]">
                <Suspense
                  fallback={
                    <div className="rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-3 text-xs text-[var(--db-text-muted)] shadow-lg">
                      {t.loading}
                    </div>
                  }
                >
                  <LazyRichTextEditor
                    value={initial}
                    ariaLabel={ctx.column.name}
                    saveLabel={t.save}
                    cancelLabel={t.cancel}
                    onCommit={(val) => ctx.commit(val, 'none')}
                    onCancel={ctx.cancel}
                  />
                </Suspense>
              </div>
            )
          }
          return baseLongText.editor?.(ctx)
        },
      },
    })
  }, [t.loading, t.save, t.cancel])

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
    if (!activeTableId || createRecords.isPending) return
    createRecords.mutate([{ values: {} }], {
      onSuccess: () => notify(t.recordAdded),
    })
  }, [activeTableId, createRecords, notify, t.recordAdded])

  // Global Shift+Enter shortcut to quickly add a record from anywhere in the table view.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Enter' && e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        if (tableModalOpen || fieldModalOpen || isEditableElement(e.target)) return
        // Grid cells handle Shift+Enter directly to avoid double-creating a record.
        if (e.target instanceof HTMLElement && e.target.closest('[data-grid-cell]')) return
        e.preventDefault()
        handleAddRow()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [handleAddRow, tableModalOpen, fieldModalOpen])

  const handleDeleteSelected = useCallback(() => {
    if (!activeTableId || selectedRows.size === 0) return
    const ids = Array.from(selectedRows)
    deleteRecords.mutate(ids, {
      onSuccess: () => {
        setSelectedRows(new Set())
        notify(t.recordsDeleted, 'info')
      },
    })
  }, [activeTableId, selectedRows, deleteRecords, setSelectedRows, notify, t.recordsDeleted])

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
      notify(t.tableCreated)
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
    let options: Record<string, unknown> | undefined
    if (newFieldType === 'longText' && newFieldRichText) {
      options = { richText: true }
    } else if (newFieldType === 'rating') {
      options = { max: newFieldRatingMax, icon: newFieldRatingIcon }
    }
    try {
      await createField.mutateAsync({
        name: newFieldName.trim(),
        type: newFieldType,
        description: newFieldDesc.trim() || undefined,
        options,
      })
      setNewFieldName('')
      setNewFieldDesc('')
      setNewFieldType('text')
      setNewFieldRichText(false)
      setNewFieldRatingMax(5)
      setNewFieldRatingIcon('star')
      setFieldModalOpen(false)
      notify(t.fieldAdded)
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
              shortcut: '⇧↵',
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

  const isSaving =
    createRecords.isPending ||
    updateRecords.isPending ||
    deleteRecords.isPending ||
    updateView.isPending

  return (
    <AppShell workspaceId={workspaceId} extraCommands={extraCommands}>
      {/* Table Tab Bar */}
      <div className="flex h-10 shrink-0 items-stretch justify-between gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3">
        <nav aria-label={t.tables} className="flex min-w-0 items-stretch gap-0.5 overflow-x-auto">
          {base ? (
            <div className="mr-2 flex shrink-0 items-center gap-2 pr-2 border-r border-[var(--db-border-subtle)]">
              <span
                aria-hidden="true"
                className="flex h-5 w-5 items-center justify-center rounded-md text-[11px] font-semibold text-white shadow-2xs"
                style={{ backgroundColor: base.color || '#2457e6' }}
              >
                {base.icon || base.name.slice(0, 1).toUpperCase()}
              </span>
              <span className="max-w-36 truncate text-xs font-semibold text-[var(--db-text)]">
                {base.name}
              </span>
            </div>
          ) : null}

          {(tables.data ?? []).map((tbl) => {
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
            <button
              type="button"
              onClick={() => setTableModalOpen(true)}
              aria-label={t.newTable}
              title={t.newTable}
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          </div>
        </nav>

        <div className="flex shrink-0 items-center gap-2">
          {presence.length > 0 ? (
            <output
              title={presence.map((u) => u.name).join(', ')}
              className="hidden items-center gap-1.5 rounded-full border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-0.5 text-xs text-[var(--db-text-muted)] sm:inline-flex"
            >
              <Users aria-hidden="true" className="h-3 w-3 text-[var(--db-accent)]" />
              <span className="sr-only">
                {t.viewingNow}: {presence.map((u) => u.name).join(', ')}
              </span>
              <span aria-hidden="true" className="tabular-nums font-medium text-[var(--db-text)]">
                {presence.length}
              </span>
            </output>
          ) : null}
        </div>
      </div>

      {/* View Toolbar */}
      <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <span className="inline-flex items-center gap-1.5 rounded-md bg-[var(--db-surface-subtle)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)]">
            <Table2 aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-accent)]" />
            {activeView?.name || t.gridView}
          </span>

          <div aria-hidden="true" className="h-4 w-px bg-[var(--db-border-subtle)]" />

          <button
            type="button"
            data-toolbar-add-record="true"
            onClick={handleAddRow}
            disabled={!activeTableId || createRecords.isPending}
            className="inline-flex min-h-8 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-xs font-medium text-[var(--db-accent-text)] shadow-2xs transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            <span>{t.addRecord}</span>
            <kbd className="ml-0.5 hidden rounded bg-white/20 px-1 py-0.5 font-sans text-[10px] leading-none sm:inline">
              ⇧↵
            </kbd>
          </button>

          <button
            type="button"
            onClick={() => setFieldModalOpen(true)}
            disabled={!activeTableId}
            className="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Columns3 aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
            <span>{t.addField}</span>
          </button>
        </div>

        <div className="flex items-center gap-2">
          {isSaving ? (
            <span className="text-xs text-[var(--db-text-muted)]" aria-live="polite">
              {t.saving}
            </span>
          ) : null}

          {selectedRows.size > 0 ? (
            <button
              type="button"
              onClick={handleDeleteSelected}
              disabled={deleteRecords.isPending}
              className="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-2.5 py-1 text-xs font-medium text-[var(--db-danger)] transition hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
            >
              <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
              {t.deleteSelected} ({selectedRows.size})
            </button>
          ) : null}
        </div>
      </div>

      {/* Optimistic save failure alert banner */}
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
              className="rounded border border-[var(--db-danger)]/40 px-2 py-0.5 font-medium hover:bg-[var(--db-danger)]/10 focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.retry}
            </button>
            <button
              type="button"
              onClick={() => setFailedEdit(null)}
              className="underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.close}
            </button>
          </div>
        </div>
      ) : null}

      {/* Main Grid Area */}
      <div className="min-h-0 flex-1">
        {tableQuery.isPending || recordsQuery.isPending ? (
          <output className="flex h-full flex-col bg-[var(--db-surface)]" aria-busy="true">
            <span className="sr-only">{t.loading}</span>
            <div className="flex h-9 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)]">
              <div className="w-16 shrink-0 border-r border-[var(--db-border)]" />
              {[0, 1, 2, 3].map((colIdx) => (
                <div
                  key={colIdx}
                  className="flex w-44 shrink-0 items-center border-r border-[var(--db-border)] px-3"
                >
                  <div className="h-3 w-24 rounded bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
                </div>
              ))}
            </div>
            {[0, 1, 2, 3, 4, 5].map((rowIdx) => (
              <div key={rowIdx} className="flex h-9 border-b border-[var(--db-border-subtle)]">
                <div className="flex w-16 shrink-0 items-center justify-center border-r border-[var(--db-border)] bg-[var(--db-surface-subtle)] text-xs text-[var(--db-text-muted)]/40">
                  {rowIdx + 1}
                </div>
                {[0, 1, 2, 3].map((colIdx) => (
                  <div
                    key={colIdx}
                    className="flex w-44 shrink-0 items-center border-r border-[var(--db-border-subtle)] px-3"
                  >
                    <div className="h-3 w-28 rounded bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
                  </div>
                ))}
              </div>
            ))}
          </output>
        ) : tableQuery.error ? (
          <div className="p-6">
            <div
              role="alert"
              className="rounded-xl border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
            >
              {describeError(tableQuery.error)}
            </div>
          </div>
        ) : (
          <Grid
            columns={columns}
            rows={rows}
            totalCount={totalCount}
            cellRegistry={cellRegistry}
            users={membersQuery.data ?? undefined}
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
            addRowShortcut="⇧↵"
            addColumnLabel={t.addField}
            recordCountLabel={t.records}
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
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setTableModalOpen(false)}
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createTable.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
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
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div>
            <label htmlFor={fieldTypeId} className="mb-1.5 block text-sm font-medium">
              {t.fieldType}
            </label>
            <select
              id={fieldTypeId}
              value={newFieldType}
              onChange={(e) => setNewFieldType(e.target.value as FieldType)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
            >
              {FIELD_TYPES.map((type) => (
                <option key={type} value={type}>
                  {fieldTypeLabel(type, t)}
                </option>
              ))}
            </select>
          </div>

          {newFieldType === 'longText' ? (
            <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
              <input
                type="checkbox"
                checked={newFieldRichText}
                onChange={(e) => setNewFieldRichText(e.target.checked)}
                className="h-4 w-4 rounded accent-[var(--db-accent)]"
              />
              <span>{t.fieldRichTextToggle}</span>
            </label>
          ) : null}

          {newFieldType === 'rating' ? (
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label htmlFor={fieldRatingMaxId} className="mb-1.5 block text-sm font-medium">
                  {t.fieldRatingMax}
                </label>
                <input
                  id={fieldRatingMaxId}
                  type="number"
                  min={1}
                  max={10}
                  value={newFieldRatingMax}
                  onChange={(e) =>
                    setNewFieldRatingMax(Math.max(1, Math.min(10, Number(e.target.value) || 5)))
                  }
                  className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                />
              </div>
              <div>
                <label htmlFor={fieldRatingIconId} className="mb-1.5 block text-sm font-medium">
                  {t.fieldRatingIcon}
                </label>
                <select
                  id={fieldRatingIconId}
                  value={newFieldRatingIcon}
                  onChange={(e) => setNewFieldRatingIcon(e.target.value)}
                  className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                >
                  <option value="star">Star</option>
                  <option value="heart">Heart</option>
                  <option value="thumbsUp">Thumbs up</option>
                  <option value="flag">Flag</option>
                  <option value="flame">Flame</option>
                </select>
              </div>
            </div>
          ) : null}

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
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setFieldModalOpen(false)}
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createField.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.create}
            </button>
          </div>
        </form>
      </Modal>
    </AppShell>
  )
}
