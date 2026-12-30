import type {
  GridCellEdit,
  GridCellSaveError,
  GridClipboardError,
  GridColumn,
  GridRow,
} from '@deskdb/grid'
import { useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouter } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { AppShell } from '../components/AppShell'
import { AttachmentCover } from '../components/AttachmentField'
import { BulkJobStatus } from '../components/BulkJobStatus'
import type { PaletteCommand } from '../components/CommandPalette'
import { RowBulkActions } from '../components/RowBulkActions'
import { SelectAllMatching } from '../components/SelectAllMatching'
import { useToast } from '../components/Toast'
import { useA11y } from '../lib/a11y'
import { describe as describeError, missing } from '../lib/api/errors'
import { numberToText } from '../lib/api/exact'
import type { RecordsPage } from '../lib/api/generated'
import { type CountKind, formatCount } from '../lib/api/largeTable'
import {
  invalidateTableData,
  keys,
  useBase,
  useBases,
  useRecord,
  useRecordGroups,
  useRecordSummaries,
  useRecords,
  useSession,
  useTable,
  useTables,
  useWorkspaceMembers,
} from '../lib/api/queries'
import { type AttachmentCellPath, uploadFile } from '../lib/attachments'
import { dateValue, shiftEventDate } from '../lib/calendar'
import { hasGroupTotal, isDerived } from '../lib/fieldTypes'
import { useGridLabels } from '../lib/gridLabels'
import { groupRows } from '../lib/groupedRows'
import { fill, useI18n } from '../lib/i18n'
import { lazyDialog } from '../lib/lazyDialog'
import { linkOptionsOf } from '../lib/links'
import { usePermissionsIn } from '../lib/permissions'
import { showMasks } from '../lib/personalMask'
import {
  useBaseRealtime,
  useLinkedTablesRealtime,
  useTableRealtime,
  useWorkspaceRealtime,
} from '../lib/realtime-context'
import { useLinkLabels, useLinkPicker } from '../lib/useLinks'
import { cellKey, useRecordEditing } from '../lib/useRecordEditing'
import { ROW_HEIGHTS } from '../lib/viewConfig'
import {
  parseScroll,
  readViewState,
  saveViewState,
  scrollParam,
  type ViewSearch,
  viewStateKey,
} from '../lib/viewLocation'
import { SaveFailureBanner, ScreenReaderOffer } from './base/Banners'
import { RecordDrawerPanel } from './base/RecordDrawerPanel'
import { buildSummaryColumns } from './base/summaryColumns'
import { TableTabBar } from './base/TableTabBar'
import { useBaseShortcuts } from './base/useBaseShortcuts'
import { useCalendarJump } from './base/useCalendarJump'
import { useCellRegistry } from './base/useCellRegistry'
import { useFieldEditing } from './base/useFieldEditing'
import { useRowSelection } from './base/useRowSelection'
import { useTableCommands } from './base/useTableCommands'
import { useViewActions } from './base/useViewActions'
import { useViewConfigWriter } from './base/useViewConfigWriter'
import { kanbanCounts, useViewModel } from './base/useViewModel'
import { ViewBody } from './base/ViewBody'
import { ViewToolbar } from './base/ViewToolbar'
import type { ViewContext } from './base/viewContext'

// Loaded when first opened, which keeps them out of the first load of a table.
const ImportExportModal = lazyDialog(() =>
  import('../components/ImportExportModal').then((m) => m.ImportExportModal),
)
const KeyboardHelpModal = lazyDialog(() =>
  import('../components/KeyboardHelpModal').then((m) => m.KeyboardHelpModal),
)
const TableCreateDialog = lazyDialog(() =>
  import('../components/TableCreateDialog').then((m) => m.TableCreateDialog),
)

/**
 * A base's table and the view open on it. The page reads the queries and the
 * address, and wires the parts together: the tab bar, the toolbar, the body
 * of the view kind (see `base/viewRegistry`), the record drawer and the field
 * dialogs.
 */
export function BasePage({
  baseId,
  tableId,
  viewId,
  viewSearch,
}: {
  baseId: string
  tableId?: string
  viewId?: string
  viewSearch?: ViewSearch
}) {
  const recordId = viewSearch?.record
  const { t, locale } = useI18n()
  const { screenReaderMode, offerScreenReaderMode } = useA11y()
  const gridLabels = useGridLabels()
  const [keyboardHelpOpen, setKeyboardHelpOpen] = useState(false)
  const { notify } = useToast()
  const { session } = useSession()
  const navigate = useNavigate()
  const router = useRouter()
  const queryClient = useQueryClient()

  const baseQuery = useBase(baseId)
  // The base names its workspace; until it is known, nothing is allowed.
  const workspaceId = baseQuery.data?.workspaceId
  const bases = useBases(workspaceId)
  const base = bases.data?.find((b) => b.id === baseId) ?? baseQuery.data
  useWorkspaceRealtime(workspaceId)
  // What the role allows. The server refuses everything else; the page only
  // leaves out the controls that would be refused. The base answers the role
  // in it, which a base role or granular rules may narrow below the workspace role.
  const permissions = usePermissionsIn(workspaceId, baseQuery.data)
  const canWrite = permissions.can('records.write')
  const canEditSchema = permissions.can('schema.edit')
  const canEditViews = permissions.can('views.edit')
  const canManageOptions = canEditSchema
  const members = useWorkspaceMembers(workspaceId).data ?? undefined

  const tables = useTables(baseId)
  const activeTableId = tableId ?? tables.data?.[0]?.id

  const presence = useTableRealtime(activeTableId, (progress) => {
    if (progress.state === 'done') notify(t.fieldConversionDone, 'info')
    else if (progress.state === 'failed') {
      notify(fill(t.fieldConversionFailed, { reason: progress.error ?? '' }), 'error')
    }
  })
  const tableQuery = useTable(activeTableId)
  const tableFields = tableQuery.data?.fields
  useBaseRealtime(baseId, tableFields?.some(isDerived) ? activeTableId : undefined)
  // The tables the link fields point at are followed too, so a renamed
  // record shows up in the cells that link to it.
  const linkedTableIds = useMemo(
    () => [
      ...new Set(
        (tableFields ?? []).flatMap((field) => {
          const link = linkOptionsOf(field)
          return link && link.targetTableId !== activeTableId ? [link.targetTableId] : []
        }),
      ),
    ],
    [tableFields, activeTableId],
  )
  useLinkedTablesRealtime(linkedTableIds)
  const tableViews = tableQuery.data?.views
  const selectedView = viewId ? tableViews?.find((view) => view.id === viewId) : tableViews?.[0]
  // A shared view the role may not change behaves like a locked one: it can
  // be read and searched, and its settings stay as they are.
  const activeView = useMemo(
    () =>
      selectedView && !selectedView.personal && !canEditViews && !selectedView.locked
        ? { ...selectedView, locked: true }
        : selectedView,
    [selectedView, canEditViews],
  )
  const activeViewId = activeView?.id
  const recordQuery = useRecord(activeViewId ? activeTableId : undefined, recordId)
  const userId = session?.user.id
  const viewportKey = userId && activeViewId ? viewStateKey(userId, activeViewId) : ''
  const linkedSelection = viewSearch?.selection
  const linkedScroll = viewSearch?.scroll
  const initialScroll = useMemo(
    () => parseScroll(readViewState(viewportKey, 'scroll', linkedScroll)),
    [viewportKey, linkedScroll],
  )

  const model = useViewModel({ fields: tableFields, view: activeView, canWrite, locale, t })
  const { config, kind, orderedFields, allColumns, columns, hiddenFieldIds } = model
  const viewWriter = useViewConfigWriter(activeTableId, activeView)
  const recordEdits = useRecordEditing(activeTableId ?? '', t.gridBatchLimit)
  const tableCommands = useTableCommands(baseId, activeTableId, tables.data)

  const [lockedSearch, setLockedSearch] = useState<{ viewId: string; value: string }>()
  const [findRequest, setFindRequest] = useState({ tableId: activeTableId, count: 0 })
  const [collapsed, setCollapsed] = useState<{ viewId?: string; ids: Set<string> }>({
    ids: new Set(),
  })
  const [transferModal, setTransferModal] = useState<'import' | 'export' | null>(null)

  useEffect(() => {
    document.title = [tableQuery.data?.name, base?.name, t.appName].filter(Boolean).join(' · ')
  }, [tableQuery.data?.name, base?.name, t.appName])

  useEffect(() => {
    if (!viewId && activeTableId && activeViewId) {
      void navigate({
        to: '/bases/$baseId/tables/$tableId/views/$viewId',
        params: { baseId, tableId: activeTableId, viewId: activeViewId },
        search: viewSearch ?? {},
        replace: true,
        resetScroll: false,
      })
    }
  }, [activeTableId, activeViewId, baseId, navigate, viewId, viewSearch])

  // What the view asks of the server.
  const searchTerm =
    activeView?.locked && lockedSearch?.viewId === activeView.id
      ? lockedSearch.value
      : (config.search ?? '')
  const search = {
    search: searchTerm || undefined,
    searchFieldIds: searchTerm ? columns.map((column) => column.id) : undefined,
  }
  const recordsQuery = useRecords(activeViewId && kind?.loadsRecords ? activeTableId : undefined, {
    limit: 200,
    includeCount: true,
    filter: config.filter,
    sorts: model.recordSorts.length ? model.recordSorts : undefined,
    ...search,
    colorByFieldId: config.colorByFieldId,
    colorRules: config.colorRules?.length ? config.colorRules : undefined,
    calendarWindow: model.calendar.window,
  })
  const recordGroupsQuery = useRecordGroups(activeTableId, {
    groupFields: model.kanban.field ? [model.kanban.field.id] : model.groups.map((g) => g.fieldId),
    filter: config.filter,
    ...search,
    summaryFields: columns.filter(hasGroupTotal).map(({ id }) => id),
  })
  const summaryQuery = useRecordSummaries(activeTableId, {
    columns: config.summaries ?? [],
    filter: config.filter,
    ...search,
  })

  // A calendar whose first month is empty moves to the nearest month with records.
  const calendarJump = useCalendarJump({
    viewId: activeViewId,
    tableId: activeTableId,
    active:
      activeView?.kind === 'calendar' &&
      !model.calendar.positioned &&
      recordsQuery.isSuccess &&
      !recordsQuery.isFetching &&
      (recordsQuery.data?.pages ?? []).every((page) => (page.records ?? []).length === 0),
    startField: model.calendar.start,
    filter: config.filter,
    search: search.search,
    searchFieldIds: search.searchFieldIds,
    setFocus: model.calendar.setFocus,
  })

  const rows = useMemo<GridRow[]>(
    () =>
      (recordsQuery.data?.pages ?? []).flatMap((page) =>
        (page.records ?? []).map((record) => ({
          id: record.id,
          values: showMasks(record.values ?? {}),
          rowColor: record.rowColor,
          cellColors: record.cellColors,
          evaluationErrors: record.errors,
        })),
      ),
    [recordsQuery.data?.pages],
  )
  const openedRecord = missing(recordQuery.error)
    ? undefined
    : recordQuery.data
      ? {
          id: recordQuery.data.id,
          values: showMasks(recordQuery.data.values ?? {}),
          evaluationErrors: recordQuery.data.errors,
        }
      : rows.find(({ id }) => id === recordId)

  // What linked records are called. The columns the grid and the drawer show carry the labels.
  const labelRecords = useMemo(() => [...rows, recordQuery.data], [rows, recordQuery.data])
  const linkLabels = useLinkLabels({
    tableId: activeTableId,
    fields: orderedFields,
    records: labelRecords,
    untitled: t.viewUntitled,
    users: members,
  })
  const displayColumns = useMemo<GridColumn[]>(
    () =>
      Object.keys(linkLabels).length === 0
        ? allColumns
        : allColumns.map((column) => {
            const labels = linkLabels[column.id]
            return labels ? { ...column, linkLabels: labels } : column
          }),
    [allColumns, linkLabels],
  )
  const displayVisibleColumns = useMemo(
    () => displayColumns.filter((column) => !hiddenFieldIds.has(column.id)),
    [displayColumns, hiddenFieldIds],
  )
  const picker = useLinkPicker({
    tableId: activeTableId,
    fields: orderedFields,
    users: members,
    untitled: t.viewUntitled,
    canCreate: canManageOptions,
    onError: useCallback((error: unknown) => notify(describeError(error), 'error'), [notify]),
  })

  // Counts, which on a large table are an estimate or stop at a cap.
  const totalCount = recordsQuery.data?.pages[0]?.total
  const countKind = recordsQuery.data?.pages[0]?.countKind as CountKind | undefined
  const totalText =
    totalCount !== undefined && countKind && countKind !== 'exact'
      ? formatCount(totalCount, countKind, locale, (count) => fill(t.largeCountAbout, { count }))
      : undefined
  const totalTitle =
    countKind === 'estimate'
      ? t.largeCountEstimateTitle
      : countKind === 'capped'
        ? t.largeCountCappedTitle
        : undefined
  const matchingText = totalText ?? (totalCount ?? rows.length).toLocaleString(locale)

  const selection = useRowSelection({
    tableId: activeTableId,
    viewportKey,
    linkedSelection,
    rows,
    hasMoreRows: Boolean(recordsQuery.hasNextPage),
    canWrite,
    writableColumns: allColumns.filter((column) => !column.readOnly),
    query: { filter: config.filter, ...search },
    recordEdits,
  })

  const grouped = useMemo(
    () =>
      groupRows(
        rows,
        model.groups.flatMap(({ fieldId }) => {
          const field = allColumns.find((column) => column.id === fieldId)
          return field ? [field] : []
        }),
        collapsed.viewId === activeViewId ? collapsed.ids : new Set(),
        recordGroupsQuery.groups ?? [],
        t.gridGroupEmpty,
        members,
      ),
    [
      rows,
      model.groups,
      allColumns,
      activeViewId,
      collapsed,
      recordGroupsQuery.groups,
      t.gridGroupEmpty,
      members,
    ],
  )
  const collapseGroups = (change: (ids: Set<string>) => Set<string>) =>
    setCollapsed((previous) => ({
      viewId: activeViewId,
      ids: change(new Set(previous.viewId === activeViewId ? previous.ids : [])),
    }))

  // Editing records.
  const commitCells = (edits: GridCellEdit[]) => {
    void recordEdits.edit(edits).catch((err) => notify(describeError(err), 'error'))
  }
  const insertAndThen = (values: Record<string, unknown>[], then: () => void) =>
    void recordEdits.insert(values).then(then, (error) => notify(describeError(error), 'error'))
  const openRecord = (record?: string) => {
    if (!activeTableId || !activeViewId || (record === undefined && !recordId)) return
    void navigate({
      to: '/bases/$baseId/tables/$tableId/views/$viewId',
      params: { baseId, tableId: activeTableId, viewId: activeViewId },
      search: (previous) => ({ ...previous, record, comment: undefined }),
      replace: Boolean(recordId),
      resetScroll: false,
    })
  }
  const addRow = () => {
    if (!activeTableId || recordEdits.creating || kind?.loadsRecords === false || !canWrite) return
    insertAndThen([{}], () => notify(t.recordAdded))
  }
  const addAndOpenRecord = (values: Record<string, unknown>) => {
    const location = router.state.location.pathname
    void recordEdits.insert([values]).then(
      (created) => {
        if (created[0] && router.state.location.pathname === location) openRecord(created[0])
      },
      (error) => notify(describeError(error), 'error'),
    )
  }
  const moveHistory = (redo: boolean) => {
    void recordEdits.move(redo).catch((err) => notify(describeError(err), 'error'))
  }

  const refreshAttachments = async ({ tableId }: AttachmentCellPath) => {
    await invalidateTableData(queryClient, tableId)
  }
  const uploadAttachments = async (path: AttachmentCellPath, files: File[]) => {
    const failures: string[] = []
    for (const file of files) {
      try {
        await uploadFile(path, file)
      } catch (error) {
        failures.push(`${file.name}: ${describeError(error)}`)
      }
    }
    await refreshAttachments(path)
    if (failures.length) throw new Error(failures.join('\n'))
  }

  const cellErrors = new Map<string, GridCellSaveError>()
  for (const failure of recordEdits.failures) {
    for (const edit of failure.edits) {
      cellErrors.set(cellKey(edit), {
        message: failure.message,
        value: edit.value,
        retry: () => commitCells(failure.edits),
        revert: () => recordEdits.revert(failure),
      })
    }
  }
  const failedEdit = recordEdits.failures.at(-1)

  const fieldEditing = useFieldEditing({
    tableId: activeTableId,
    fields: tableFields,
    tables: tables.data,
    users: members,
    view: activeView,
    canEditSchema,
    canManageOptions,
    saving: viewWriter.saving,
    orderedFields,
    visibleColumns: displayVisibleColumns,
    updateConfig: viewWriter.updateConfig,
  })

  const viewActions = useViewActions({
    baseId,
    tableId: activeTableId,
    routeViewId: viewId,
    views: tableViews,
    activeViewId,
    userId,
    linkedScroll,
    selectedRows: selection.selectedRows,
    writeMetadata: viewWriter.updateMetadata,
  })

  useBaseShortcuts({
    blocked: tableCommands.createOpen || fieldEditing.modalOpen || transferModal !== null,
    history: recordEdits,
    onHistory: moveHistory,
    onAddRecord: addRow,
  })

  const cellRegistry = useCellRegistry(activeTableId)
  const ctx: ViewContext | undefined =
    activeView && activeTableId
      ? {
          baseId,
          tableId: activeTableId,
          view: activeView,
          config,
          columns: displayColumns,
          visibleColumns: displayVisibleColumns,
          fieldColumns: allColumns,
          attachmentColumns: model.attachmentColumns,
          users: members,
          canWrite,
          rows,
          filter: config.filter,
          sorts: model.recordSorts,
          search: searchTerm,
          workspaceTimeZone: session?.workspaces?.find((w) => w.id === workspaceId)?.timeZone,
          scroll: {
            key: `${activeViewId}-${linkedScroll ?? ''}`,
            initial: initialScroll,
            onChange: (position) => {
              if (viewportKey)
                saveViewState(viewportKey, 'scroll', scrollParam(position), linkedScroll)
            },
          },
          paging: {
            hasMore: Boolean(recordsQuery.hasNextPage),
            loadingMore: recordsQuery.isFetchingNextPage,
            loadMore: () => {
              if (recordsQuery.hasNextPage && !recordsQuery.isFetchingNextPage)
                void recordsQuery.fetchNextPage()
            },
          },
          save: viewWriter.updateConfig,
          openRecord,
          openRecordInTable: (table, record) =>
            void navigate({
              to: '/bases/$baseId/tables/$tableId',
              params: { baseId, tableId: table },
              search: { record },
            }),
          commitCells,
          addAndOpen: addAndOpenRecord,
          createFormRecord: canWrite
            ? async (values) => {
                const [id] = await recordEdits.insert([values], activeView.id)
                if (!id) throw new Error(t.saveFailed)
                return id
              }
            : undefined,
          uploadAttachments,
          renderCover: (row, field, fit) =>
            field ? (
              <AttachmentCover
                path={{ tableId: activeTableId, recordId: row.id, fieldId: field.id }}
                value={row.values[field.id]}
                fit={fit}
              />
            ) : null,
          kanban: {
            field: model.kanban.field,
            coverField: model.kanban.coverField,
            counts: kanbanCounts(model.kanban.field, members, recordGroupsQuery.groups),
          },
          calendar: {
            ...model.calendar,
            jump: calendarJump,
            moveRecord: (row, days) => {
              const { start, end } = model.calendar
              if (!start) return
              commitCells(
                [start, end].flatMap((field) => {
                  if (!field) return []
                  const value = shiftEventDate(row.values[field.id], field, days)
                  return value ? [{ rowId: row.id, columnId: field.id, value }] : []
                }),
              )
            },
          },
          galleryCoverField: model.galleryCoverField,
          grouping: {
            rows: grouped.rows,
            headers: grouped.headers,
            labels: gridLabels.group,
            toggle: (id) =>
              collapseGroups((ids) => {
                if (ids.has(id)) ids.delete(id)
                else ids.add(id)
                return ids
              }),
            addTo: (groupId) => {
              const values = grouped.values.get(groupId)
              if (activeTableId && values) insertAndThen([values], () => notify(t.recordAdded))
            },
          },
          grid: {
            totalCount,
            totalText,
            totalTitle,
            summaryColumns: buildSummaryColumns(columns, config.summaries, summaryQuery.data, t),
            rowHeight: config.rowHeight ?? 'medium',
            frozenColumnCount: Math.min(
              columns.length,
              config.columns?.frozen ?? (columns[0]?.isPrimary ? 1 : 0),
            ),
            cellRegistry,
            selectedRowIds: selection.selectedRows,
            onSelectionChange: selection.setSelectedRows,
            onPasteNewRows: canWrite
              ? (pasted) =>
                  void recordEdits
                    .insert(pasted)
                    .catch((err) => notify(describeError(err), 'error'))
              : undefined,
            onUploadFiles: canWrite
              ? (record, fieldId, files) => {
                  void uploadAttachments(
                    { tableId: activeTableId, recordId: record, fieldId },
                    files,
                  ).catch((error) => notify(describeError(error), 'error'))
                }
              : undefined,
            onClipboardError: (error: GridClipboardError) =>
              notify(
                error.kind === 'doesNotFit'
                  ? t.gridPasteDoesNotFit
                  : fill(t.gridPasteInvalid, { field: error.column }),
                'error',
              ),
            onCreateSelectOption: canManageOptions ? fieldEditing.createSelectOption : undefined,
            searchLinkRecords: picker.search,
            createLinkRecord: picker.create,
            onAddRow: canWrite ? addRow : undefined,
            onAddColumn: canEditSchema ? fieldEditing.openCreate : undefined,
            onColumnReorder: fieldEditing.canReorderColumns
              ? fieldEditing.reorderColumns
              : undefined,
            onHeaderMenu:
              canEditSchema || !activeView.locked ? fieldEditing.openHeaderMenu : undefined,
            cellErrors,
            ariaLabel: tableQuery.data?.name ?? t.tables,
            onFind: () =>
              setFindRequest((current) => ({ tableId: activeTableId, count: current.count + 1 })),
            matching: recordsQuery.data?.pages?.[0]?.matching,
            screenReaderMode,
            onShowKeyboardHelp: () => setKeyboardHelpOpen(true),
          },
        }
      : undefined

  const extraCommands: PaletteCommand[] = [
    {
      id: 'action:base-overview',
      label: t.baseOverviewTitle,
      group: t.tables,
      onSelect: () => {
        void navigate({ to: '/bases/$baseId', params: { baseId } })
      },
    },
    ...(tables.data ?? []).map((tbl) => ({
      id: `table:${tbl.id}`,
      label: tbl.name,
      group: t.tables,
      onSelect: () => {
        void navigate({ to: '/bases/$baseId/tables/$tableId', params: { baseId, tableId: tbl.id } })
      },
    })),
    ...(canEditSchema
      ? [
          {
            id: 'action:new-table',
            label: t.newTable,
            group: t.tables,
            onSelect: () => tableCommands.setCreateOpen(true),
          },
        ]
      : []),
    ...(activeTableId && canWrite
      ? [
          {
            id: 'action:add-record',
            label: t.addRecord,
            group: tableQuery.data?.name ?? t.tables,
            shortcut: '⇧↵',
            onSelect: addRow,
          },
        ]
      : []),
    ...(activeTableId && canEditSchema
      ? [
          {
            id: 'action:add-field',
            label: t.addField,
            group: tableQuery.data?.name ?? t.tables,
            onSelect: fieldEditing.openCreate,
          },
        ]
      : []),
  ]

  return (
    <AppShell workspaceId={workspaceId} searchBaseId={baseId} extraCommands={extraCommands}>
      <TableTabBar
        baseId={baseId}
        base={base}
        tables={tables.data}
        activeTableId={activeTableId}
        table={tableQuery.data}
        permissions={permissions}
        canEditSchema={canEditSchema}
        presence={presence}
        tableIsEmpty={totalCount === 0 && !searchTerm && !config.filter}
        actions={{
          pending: tableCommands.pending,
          onRename: tableCommands.rename,
          onDuplicate: tableCommands.duplicate,
          onTrash: tableCommands.trash,
        }}
        onNewTable={() => tableCommands.setCreateOpen(true)}
      />

      <ViewToolbar
        tableId={activeTableId}
        tableLoaded={Boolean(tableQuery.data)}
        view={activeView}
        views={tableViews ?? []}
        kind={kind}
        viewActions={viewActions}
        permissions={{
          canWrite,
          canEditSchema,
          canEditViews,
          canShare: permissions.can('share.manage'),
          canImport: permissions.can('data.import'),
        }}
        config={config}
        save={viewWriter.updateConfig}
        fields={orderedFields}
        columns={columns}
        groups={model.groups}
        sorts={model.sorts}
        filter={config.filter}
        search={searchTerm}
        onSearch={(value) => {
          if (activeView?.locked) setLockedSearch({ viewId: activeView.id, value })
          else viewWriter.updateConfig((current) => ({ ...current, search: value }))
        }}
        rowHeight={config.rowHeight ?? 'medium'}
        frozenCount={ctx?.grid.frozenColumnCount ?? 0}
        collapse={{
          onAll: () => collapseGroups(() => new Set(grouped.keys)),
          onNone: () => collapseGroups(() => new Set()),
        }}
        findRequest={findRequest.tableId === activeTableId ? findRequest.count : 0}
        users={members}
        history={{
          canUndo: recordEdits.canUndo,
          canRedo: recordEdits.canRedo,
          saving: recordEdits.saving,
          creating: recordEdits.creating,
          move: moveHistory,
        }}
        viewSaving={viewWriter.saving}
        saving={recordEdits.saving || viewWriter.saving}
        onAddRecord={addRow}
        onAddField={fieldEditing.openCreate}
        onTransfer={setTransferModal}
        onKeyboardHelp={() => setKeyboardHelpOpen(true)}
      />

      {offerScreenReaderMode && kind?.gridToolbar ? <ScreenReaderOffer /> : null}

      {failedEdit ? (
        <SaveFailureBanner
          message={failedEdit.message}
          onRetry={() => commitCells(failedEdit.edits)}
          onRevert={() => recordEdits.revert(failedEdit)}
        />
      ) : null}

      {selection.bulkJobId && activeTableId ? (
        <BulkJobStatus
          key={selection.bulkJobId}
          tableId={activeTableId}
          jobId={selection.bulkJobId}
          onClose={selection.closeJob}
        />
      ) : null}
      {selection.offerSelectAll || selection.byFilter ? (
        <SelectAllMatching
          loaded={rows.length}
          totalText={matchingText}
          all={selection.byFilter}
          onSelectAll={() => selection.selectByFilter(true)}
          onClear={() => selection.selectByFilter(false)}
        />
      ) : null}
      {recordGroupsQuery.truncated ? (
        <p role="status" className="border-b border-[var(--db-border)] px-3 py-1 text-xs">
          {fill(t.largeGroupsCut, { limit: recordGroupsQuery.groupLimit.toLocaleString(locale) })}
        </p>
      ) : null}

      <div className="relative min-h-0 flex-1">
        <ViewBody
          baseId={baseId}
          tableLoaded={Boolean(tableQuery.data)}
          tablePending={tableQuery.isPending}
          tableError={tableQuery.error}
          recordsPending={Boolean(activeView && kind?.loadsRecords && recordsQuery.isPending)}
          recordsError={recordsQuery.error}
          routeViewId={viewId}
          kind={kind}
          ctx={ctx}
        />
        {canWrite ? (
          <RowBulkActions
            key={`bulk-${activeViewId}`}
            rows={selection.bulkRows}
            columns={displayVisibleColumns}
            writableColumns={displayColumns.filter((column) => !column.readOnly)}
            users={members}
            onDelete={selection.deleteSelected}
            onDuplicate={selection.duplicateSelected}
            onApply={recordEdits.edit}
            onClear={selection.clear}
            byFilter={
              selection.byFilter
                ? {
                    total: matchingText,
                    onSet: (columnId, value) =>
                      selection.startFilterJob('update', { [columnId]: value }),
                    onDelete: () => selection.startFilterJob('delete'),
                  }
                : undefined
            }
          />
        ) : null}
      </div>

      <RecordDrawerPanel
        tableId={activeTableId}
        recordId={recordId}
        viewOpen={Boolean(activeViewId)}
        record={openedRecord}
        error={recordQuery.error}
        columns={displayColumns}
        hiddenFields={hiddenFieldIds}
        users={members}
        commentId={viewSearch?.comment}
        canWrite={canWrite}
        canComment={permissions.can('comments.write')}
        rows={rows}
        paging={{
          hasNextPage: Boolean(recordsQuery.hasNextPage),
          isFetchingNextPage: recordsQuery.isFetchingNextPage,
          fetchNextPage: () => recordsQuery.fetchNextPage({ cancelRefetch: false }),
        }}
        openRecord={openRecord}
        save={recordEdits.edit}
        uploadAttachments={uploadAttachments}
        refreshAttachments={refreshAttachments}
        searchLinkRecords={picker.search}
        createLinkRecord={picker.create}
      />

      {/* A table can be a time series, so creating one asks for its kind of storage. */}
      <TableCreateDialog
        open={tableCommands.createOpen}
        onClose={() => tableCommands.setCreateOpen(false)}
        pending={tableCommands.create.isPending}
        error={tableCommands.create.error ? describeError(tableCommands.create.error) : undefined}
        onCreate={tableCommands.onCreate}
      />

      <KeyboardHelpModal open={keyboardHelpOpen} onClose={() => setKeyboardHelpOpen(false)} />

      {fieldEditing.dialogs}

      {activeTableId ? (
        <ImportExportModal
          open={transferModal !== null}
          mode={transferModal ?? 'import'}
          tableId={activeTableId}
          fields={orderedFields}
          viewId={activeViewId}
          visibleFieldIds={columns.map((c) => c.id)}
          filter={config.filter}
          sorts={model.recordSorts}
          search={searchTerm}
          onClose={() => setTransferModal(null)}
          onImported={(summary) => {
            notify(summary)
            void queryClient.invalidateQueries({ queryKey: keys.table(activeTableId) })
            void invalidateTableData(queryClient, activeTableId)
          }}
          onExported={() => notify(t.exportStarted)}
        />
      ) : null}
    </AppShell>
  )
}
