import {
  createCellRegistry,
  defaultCellRegistry,
  Grid,
  type GridA11yLabels,
  type GridCellEdit,
  type GridCellSaveError,
  type GridClipboardError,
  type GridColumn,
  type GridGroupLabels,
  type GridRow,
  type GridSummaryColumn,
  getSelectOptions,
  type LinkEditorLabels,
  type LinkRecord,
  type LinkRecordPage,
  parseClipboardCell,
  type SelectEditorLabels,
  type SelectOption,
} from '@deskdb/grid'
import { type InfiniteData, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useRouter } from '@tanstack/react-router'
import {
  Accessibility,
  Columns3,
  Download,
  Eye,
  Keyboard,
  Plus,
  Redo2,
  Shield,
  Undo2,
  Upload,
} from 'lucide-react'
import { lazy, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { AppShell } from '../components/AppShell'
import { AttachmentCover, AttachmentField, AttachmentGridCell } from '../components/AttachmentField'
import { BulkJobStatus } from '../components/BulkJobStatus'
import type { ChartSettings } from '../components/ChartView'
import type { PaletteCommand } from '../components/CommandPalette'
import { FieldHeaderMenu, type FieldHeaderMenuField } from '../components/FieldHeaderMenu'
import { FieldModal, type FieldModalSubmit } from '../components/FieldModal'
import { FieldTrashDialog } from '../components/FieldTrashDialog'
import { GridOrganizeToolbar } from '../components/GridOrganizeToolbar'
import { ImportExportModal } from '../components/ImportExportModal'
import { KeyboardHelpModal } from '../components/KeyboardHelpModal'
import { LinkField } from '../components/LinkField'
import { Modal } from '../components/Modal'
import type { NetworkSettings } from '../components/NetworkView'
import { PermissionsModal } from '../components/PermissionsModal'
import { PersonalDataModal } from '../components/PersonalDataModal'
import { PersonalHiddenNotice } from '../components/PersonalHiddenNotice'
import type { GalleryFit } from '../components/RecordCollectionViews'
import { RecordComments } from '../components/RecordComments'
import { RecordDrawer } from '../components/RecordDrawer'
import { RecordHistory } from '../components/RecordHistory'
import { RowBulkActions } from '../components/RowBulkActions'
import { SearchMatchingHint } from '../components/SearchMatchingHint'
import { SelectAllMatching } from '../components/SelectAllMatching'
import { SqlAccessButton } from '../components/SqlAccess'
import { TableActions } from '../components/TableActions'
import { useToast } from '../components/Toast'
import type { TreeSettings } from '../components/TreeView'
import { ViewSwitcher } from '../components/ViewSwitcher'
import { viewRegistry } from '../components/viewRegistry'
import { useA11y } from '../lib/a11y'
import { ApiError, describe as describeError, missing } from '../lib/api/errors'
import { numberToText } from '../lib/api/exact'
import type { ColumnSummary, Filter, GridColorRule, RecordsPage, Sort } from '../lib/api/generated'
import { type CountKind, formatCount, SLOW_LIST_PROBLEM, useStartBulk } from '../lib/api/largeTable'
import {
  createLinkRecords,
  type Field,
  keys,
  linkClaimsOptions,
  rememberLinkLabel,
  searchLinkRecords,
  type Table,
  tableOptions,
  useAddSelectOption,
  useBase,
  useBases,
  useChangeField,
  useCreateField,
  useCreateTable,
  useDuplicateField,
  useFieldConversion,
  useFieldImpact,
  useManageTables,
  useManageViews,
  useMergeSelectOptions,
  useRecord,
  useRecordGroups,
  useRecordSummaries,
  useRecords,
  useSession,
  useTable,
  useTables,
  useUpdateView,
  useWorkspaceMembers,
  type View,
} from '../lib/api/queries'
import { type AttachmentCellPath, uploadFile } from '../lib/attachments'
import {
  type CalendarSettings,
  calendarDays,
  dateValue,
  dayStart,
  getCalendarWindow,
  isCalendarField,
  shiftEventDate,
  weekStartsOn,
} from '../lib/calendar'
import { type FormSettings, pruneFormSettings } from '../lib/formConditions'
import { groupRows } from '../lib/groupedRows'
import { fill, type Messages, useI18n } from '../lib/i18n'
import {
  linkClaims as collectLinkClaims,
  fieldColumn,
  linkOptionsOf,
  mergeClaims,
  primaryField,
  recordLabel,
} from '../lib/links'
import { usePermissionsIn } from '../lib/permissions'
import { showMasks } from '../lib/personalMask'
import {
  useBaseRealtime,
  useLinkedTablesRealtime,
  useTableRealtime,
  useWorkspaceRealtime,
} from '../lib/realtime-context'
import { selectColorFor } from '../lib/selectColors'
import { useLinkClaims, useLinkLabels } from '../lib/useLinks'
import { cellKey, useRecordEditing } from '../lib/useRecordEditing'
import {
  parseScroll,
  readViewState,
  saveViewState,
  scrollParam,
  selectedIDs,
  type ViewSearch,
  viewStateKey,
} from '../lib/viewLocation'

const LazyRichTextEditor = lazy(() =>
  import('../components/RichTextEditor').then((m) => ({ default: m.RichTextEditor })),
)

interface GridViewConfig {
  columns?: { order?: string[]; hidden?: string[]; sizes?: Record<string, number>; frozen?: number }
  rowHeight?: RowHeight
  sorts?: Sort[]
  groups?: Sort[]
  summaries?: ColumnSummary[]
  colorByFieldId?: string
  colorRules?: GridColorRule[]
  kanban?: { stackFieldId: string; coverFieldId?: string }
  calendar?: CalendarSettings
  gallery?: { fit: GalleryFit; coverFieldId?: string }
  form?: FormSettings
  chart?: ChartSettings // M7-D10
  tree?: TreeSettings // M7-D11
  network?: NetworkSettings // M7-D11
  filter?: Filter
  search?: string
}

const ROW_HEIGHTS = { short: 28, medium: 36, tall: 64, extraTall: 96 } as const
type RowHeight = keyof typeof ROW_HEIGHTS

/** How a field that is converted in the background shows in the grid and its menu. */
function convertingState(
  progress: { rowsDone: number; rowsTotal?: number },
  withPercent: string,
  withoutTotal: string,
): { label: string; percent?: number } {
  const total = progress.rowsTotal
  if (total === undefined || total <= 0) return { label: withoutTotal }
  const percent = Math.min(100, Math.floor((progress.rowsDone / total) * 100))
  return { label: fill(withPercent, { percent }), percent }
}

function pruneFilter(filter: Filter | undefined, fields: readonly Field[]): Filter | undefined {
  if (!filter) return undefined
  if (filter.operator === 'and' || filter.operator === 'or') {
    const args = (filter.args ?? []).flatMap((node) => {
      const current = pruneFilter(node, fields)
      return current ? [current] : []
    })
    return args.length ? { ...filter, args } : undefined
  }
  return fields.some(
    (field) => field.id === filter.fieldId && field.filterOperators?.includes(filter.operator),
  )
    ? filter
    : undefined
}

function summaryOperators(type: string, options?: unknown): string[] {
  if (type === 'formula') {
    const result = (options as { resultType?: string } | undefined)?.resultType
    type =
      result === 'boolean' ? 'checkbox' : result === 'date and time' ? 'dateTime' : (result ?? type)
  }
  const count = ['count', 'empty', 'filled', 'unique']
  if (['number', 'rating', 'autoNumber'].includes(type)) {
    return [...count, 'sum', 'average', 'min', 'max']
  }
  if (['date', 'dateTime', 'createdTime', 'lastModifiedTime'].includes(type)) {
    return [...count, 'earliest', 'latest']
  }
  return type === 'checkbox' ? [...count, 'checked'] : count
}

function summaryLabel(op: string, t: Messages): string {
  const labels: Record<string, string> = {
    count: t.gridSummaryCount,
    empty: t.gridSummaryEmpty,
    filled: t.gridSummaryFilled,
    unique: t.gridSummaryUnique,
    sum: t.gridSummarySum,
    average: t.gridSummaryAverage,
    min: t.gridSummaryMin,
    max: t.gridSummaryMax,
    earliest: t.gridSummaryEarliest,
    latest: t.gridSummaryLatest,
    checked: t.gridSummaryChecked,
  }
  return labels[op] ?? op
}

function visualConfig(config: GridViewConfig, fields: readonly Field[]): GridViewConfig {
  const colorField = fields.find((field) => field.id === config.colorByFieldId)
  return {
    ...config,
    summaries: config.summaries?.filter((item) =>
      fields.some(
        (field) =>
          field.id === item.fieldId &&
          summaryOperators(field.type, field.options).includes(item.operator),
      ),
    ),
    colorByFieldId:
      colorField && ['singleSelect', 'multiSelect'].includes(colorField.type)
        ? colorField.id
        : undefined,
    colorRules: config.colorRules?.flatMap((rule) => {
      if (rule.fieldId && !fields.some((field) => field.id === rule.fieldId)) return []
      const filter = pruneFilter(rule.filter ?? undefined, fields)
      return filter ? [{ ...rule, filter }] : []
    }),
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
  const { screenReaderMode, setScreenReaderMode, offerScreenReaderMode, dismissOffer } = useA11y()
  const [keyboardHelpOpen, setKeyboardHelpOpen] = useState(false)
  const { notify } = useToast()
  const { session } = useSession()
  const navigate = useNavigate()
  const router = useRouter()
  const queryClient = useQueryClient()
  const viewWrites = useRef(Promise.resolve())

  const baseQuery = useBase(baseId)
  // The base names its workspace; until it is known, nothing is allowed.
  const workspaceId = baseQuery.data?.workspaceId
  const bases = useBases(workspaceId)
  const base = bases.data?.find((b) => b.id === baseId) ?? baseQuery.data
  useWorkspaceRealtime(workspaceId)
  // What the role allows. The server refuses everything else; the page only
  // leaves out the controls that would be refused.
  // The base answers the role in it, which a base role or granular rules
  // may narrow below the workspace role.
  const permissions = usePermissionsIn(workspaceId, baseQuery.data)
  const [permissionsOpen, setPermissionsOpen] = useState(false)
  const [personalOpen, setPersonalOpen] = useState(false)
  const canWrite = permissions.can('records.write')
  const canEditSchema = permissions.can('schema.edit')
  const canEditViews = permissions.can('views.edit')
  const canManageOptions = canEditSchema
  const membersQuery = useWorkspaceMembers(workspaceId)
  const members = membersQuery.data ?? undefined

  const tables = useTables(baseId)
  const activeTableId = tableId ?? tables.data?.[0]?.id

  const presence = useTableRealtime(activeTableId, (progress) => {
    if (progress.state === 'done') notify(t.fieldConversionDone, 'info')
    else if (progress.state === 'failed') {
      notify(fill(t.fieldConversionFailed, { reason: progress.error ?? '' }), 'error')
    }
  })
  const tableQuery = useTable(activeTableId)
  const hasLinkedCalculations = tableQuery.data?.fields?.some(
    (field) => field.type === 'lookup' || field.type === 'rollup',
  )
  useBaseRealtime(baseId, hasLinkedCalculations ? activeTableId : undefined)
  // The tables the link fields point at are followed too, so a renamed
  // record shows up in the cells that link to it.
  const linkedTableIds = useMemo(
    () => [
      ...new Set(
        (tableQuery.data?.fields ?? []).flatMap((field) => {
          const link = linkOptionsOf(field)
          return link && link.targetTableId !== activeTableId ? [link.targetTableId] : []
        }),
      ),
    ],
    [tableQuery.data?.fields, activeTableId],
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
  const selectionKey = linkedSelection ? `${viewportKey}:${linkedSelection}` : viewportKey
  const initialScroll = useMemo(
    () => parseScroll(readViewState(viewportKey, 'scroll', linkedScroll)),
    [viewportKey, linkedScroll],
  )

  const createTable = useCreateTable(baseId)
  const manageTables = useManageTables(baseId)
  const createField = useCreateField(activeTableId ?? '')
  const changeField = useChangeField(activeTableId ?? '')
  const duplicateField = useDuplicateField(activeTableId ?? '')
  const addSelectOption = useAddSelectOption(activeTableId ?? '')
  const mergeSelectOptions = useMergeSelectOptions(activeTableId ?? '')
  const fieldConversion = useFieldConversion(activeTableId ?? '')
  const recordEdits = useRecordEditing(activeTableId ?? '', t.gridBatchLimit)
  const updateView = useUpdateView(activeTableId ?? '')
  const manageViews = useManageViews(activeTableId ?? '')

  const [selectionState, setSelectionState] = useState<{ key: string; ids: Set<string> }>({
    key: '',
    ids: new Set(),
  })
  const startingSelection = useMemo(
    () => new Set(selectedIDs(readViewState(viewportKey, 'selection', linkedSelection))),
    [viewportKey, linkedSelection],
  )
  const selectedRows = selectionState.key === selectionKey ? selectionState.ids : startingSelection
  const setSelectedRows = (ids: Set<string>) => {
    setSelectionState({ key: selectionKey, ids })
    if (viewportKey) saveViewState(viewportKey, 'selection', [...ids].join(','), linkedSelection)
  }
  const [calendarPosition, setCalendarPosition] = useState<{ viewId: string; date: Date }>()
  const [lockedSearch, setLockedSearch] = useState<{ viewId: string; value: string }>()
  const [findRequest, setFindRequest] = useState({ tableId: activeTableId, count: 0 })
  const [collapsedState, setCollapsedState] = useState<{ viewId?: string; ids: Set<string> }>({
    ids: new Set(),
  })
  const [tableModalOpen, setTableModalOpen] = useState(false)
  const [transferModal, setTransferModal] = useState<'import' | 'export' | null>(null)
  const [newTableName, setNewTableName] = useState('')
  const [fieldModalState, setFieldModalState] = useState<
    { mode: 'create' } | { mode: 'edit'; field: Field } | null
  >(null)
  const [headerMenuState, setHeaderMenuState] = useState<{
    field: FieldHeaderMenuField
    anchorRect: DOMRect
  } | null>(null)
  // The field whose trash confirmation is open, if any.
  const [trashFieldRequest, setTrashFieldRequest] = useState<FieldHeaderMenuField | null>(null)

  const tableNameId = useId()
  const fieldModalOpen = fieldModalState !== null

  const editingField = fieldModalState?.mode === 'edit' ? fieldModalState.field : undefined
  const editingImpact = useFieldImpact(editingField?.id)
  const initialField = useMemo(
    () =>
      editingField
        ? {
            ...editingField,
            options: (editingField.options ?? undefined) as Record<string, unknown> | undefined,
          }
        : undefined,
    [editingField],
  )

  const lookupLinks = useMemo(
    () =>
      (tableQuery.data?.fields ?? []).flatMap((field) =>
        field.type === 'link' && field.link
          ? [{ id: field.id, name: field.name, targetTableId: field.link.targetTableId }]
          : [],
      ),
    [tableQuery.data?.fields],
  )
  const loadLookupFields = useCallback(
    async (id: string) => {
      const table = await queryClient.ensureQueryData(tableOptions(id))
      return table.fields ?? []
    },
    [queryClient],
  )

  const cellRegistry = useMemo(() => {
    const baseLongText = defaultCellRegistry.longText
    if (!baseLongText) return defaultCellRegistry
    return createCellRegistry({
      attachment: {
        render: (ctx) =>
          activeTableId ? (
            <AttachmentGridCell
              path={{ tableId: activeTableId, recordId: ctx.row.id, fieldId: ctx.column.id }}
              value={ctx.value}
              onOpen={ctx.openRecord}
            />
          ) : null,
      },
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
  }, [activeTableId, t.loading, t.save, t.cancel])

  const selectEditorLabels = useMemo<SelectEditorLabels>(
    () => ({
      select: (column) => fill(t.selectCell, { column }),
      filter: (column) => fill(t.filterSelectCell, { column }),
      find: t.findSelectOption,
      findOrCreate: t.findOrCreateSelectOption,
      clear: t.clearSelectCell,
      empty: t.noMatchingSelectOptions,
      done: t.doneSelectCell,
      create: (name) => fill(t.createSelectOption, { name }),
      createFailed: t.createSelectOptionFailed,
    }),
    [t],
  )

  useEffect(() => {
    const tableName = tableQuery.data?.name
    const baseName = base?.name
    document.title = [tableName, baseName, t.appName].filter(Boolean).join(' · ')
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

  const viewConfig = (activeView?.config ?? {}) as GridViewConfig

  const hiddenFieldIds = useMemo(
    () => new Set(viewConfig.columns?.hidden ?? []),
    [viewConfig.columns?.hidden],
  )

  const orderedFields = useMemo(() => {
    const fields = tableQuery.data?.fields ?? []
    const order = viewConfig.columns?.order
    if (!order?.length) return fields
    const byId = new Map(fields.map((field) => [field.id, field]))
    const leading = order.flatMap((id) => {
      const field = byId.get(id)
      if (!field) return []
      byId.delete(id)
      return [field]
    })
    return [...leading, ...byId.values()]
  }, [tableQuery.data?.fields, viewConfig.columns?.order])

  const allColumns = useMemo<GridColumn[]>(() => {
    const sizes = viewConfig.columns?.sizes ?? {}
    return orderedFields.map((field) => ({
      id: field.id,
      name: field.name,
      type: field.type,
      description: field.description,
      readOnly: field.readOnly || !canWrite,
      isPrimary: field.isPrimary,
      required: field.required,
      unique: field.unique,
      defaultValue: field.defaultValue,
      width: sizes[field.id],
      options: (field.options ?? undefined) as Record<string, unknown> | undefined,
      link: field.link ?? undefined,
      converting: field.conversion
        ? convertingState(field.conversion, t.fieldConverting, t.fieldConvertingNoTotal)
        : undefined,
    }))
  }, [
    orderedFields,
    viewConfig.columns?.sizes,
    canWrite,
    t.fieldConverting,
    t.fieldConvertingNoTotal,
  ])
  const columns = useMemo(
    () => allColumns.filter((column) => !hiddenFieldIds.has(column.id)),
    [allColumns, hiddenFieldIds],
  )
  const writableColumns = useMemo(
    () => allColumns.filter((column) => !column.readOnly),
    [allColumns],
  )
  const attachmentColumns = useMemo(
    () => allColumns.filter(({ type }) => type === 'attachment'),
    [allColumns],
  )
  const kanbanCoverField = attachmentColumns.find(
    ({ id }) => id === viewConfig.kanban?.coverFieldId,
  )
  const galleryCoverField = attachmentColumns.find(
    ({ id }) => id === viewConfig.gallery?.coverFieldId,
  )
  const viewSorts = (viewConfig.sorts ?? []).filter((sort) =>
    orderedFields.some((field) => field.id === sort.fieldId && field.sortable),
  )
  const isKanban = activeView?.kind === 'kanban'
  const kanbanFields = isKanban
    ? allColumns.filter(({ type }) => type === 'singleSelect' || type === 'collaborator')
    : []
  const kanbanField =
    kanbanFields.find(({ id }) => id === viewConfig.kanban?.stackFieldId) ?? kanbanFields[0]
  const isCalendar = activeView?.kind === 'calendar'
  const calendarFields = useMemo(
    () => (isCalendar ? allColumns.filter(isCalendarField) : []),
    [allColumns, isCalendar],
  )
  const calendarStartField =
    calendarFields.find(({ id }) => id === viewConfig.calendar?.startFieldId) ?? calendarFields[0]
  const calendarEndField = calendarFields.find(
    ({ id }) => id !== calendarStartField?.id && id === viewConfig.calendar?.endFieldId,
  )
  const calendarLayout = viewConfig.calendar?.layout ?? 'month'
  const calendarFocus =
    calendarPosition && calendarPosition.viewId === activeViewId
      ? calendarPosition.date
      : new Date()
  const visibleCalendarDays = isCalendar
    ? calendarDays(calendarFocus, calendarLayout, weekStartsOn(locale))
    : []
  const calendarWindow = calendarStartField
    ? getCalendarWindow(calendarStartField.id, calendarEndField?.id, visibleCalendarDays)
    : undefined
  const isGallery = activeView?.kind === 'gallery'
  const isList = activeView?.kind === 'list'
  const isForm = activeView?.kind === 'form'
  const isChart = activeView?.kind === 'chart'
  const isTree = activeView?.kind === 'tree'
  const isNetwork = activeView?.kind === 'network'
  const showsGrid =
    !isKanban &&
    !isCalendar &&
    !isGallery &&
    !isList &&
    !isForm &&
    !isChart &&
    !isTree &&
    !isNetwork
  const supportsGrouping = showsGrid || isList
  const viewGroups = useMemo(
    () =>
      !supportsGrouping
        ? []
        : (viewConfig.groups ?? []).filter((group) =>
            orderedFields.some((field) => field.id === group.fieldId && field.sortable),
          ),
    [supportsGrouping, viewConfig.groups, orderedFields],
  )
  const groupFields = viewGroups.map(({ fieldId }) => fieldId)
  const recordSorts = [
    ...viewGroups,
    ...viewSorts.filter((sort) => !groupFields.includes(sort.fieldId)),
  ]
  const viewFilter = pruneFilter(viewConfig.filter, orderedFields)
  const searchTerm =
    activeView?.locked && lockedSearch?.viewId === activeView.id
      ? lockedSearch.value
      : (viewConfig.search ?? '')
  const visibleSettings = visualConfig(viewConfig, orderedFields)
  const recordsQuery = useRecords(activeViewId && !isForm ? activeTableId : undefined, {
    limit: 200,
    includeCount: true,
    filter: viewFilter,
    sorts: recordSorts.length ? recordSorts : undefined,
    search: searchTerm || undefined,
    searchFieldIds: searchTerm ? columns.map((column) => column.id) : undefined,
    colorByFieldId: visibleSettings.colorByFieldId,
    colorRules: visibleSettings.colorRules?.length ? visibleSettings.colorRules : undefined,
    calendarWindow,
  })
  const recordGroupsQuery = useRecordGroups(activeTableId, {
    groupFields: kanbanField ? [kanbanField.id] : groupFields,
    filter: viewFilter,
    search: searchTerm || undefined,
    searchFieldIds: searchTerm ? columns.map((column) => column.id) : undefined,
    summaryFields: columns
      .filter(
        (column) =>
          column.type === 'number' ||
          column.type === 'checkbox' ||
          (column.type === 'formula' &&
            ['number', 'boolean'].includes(String(column.options?.resultType))),
      )
      .map(({ id }) => id),
  })
  const kanbanCounts = new Map<string, number>()
  if (kanbanField) {
    const choices =
      kanbanField.type === 'collaborator'
        ? (membersQuery.data ?? [])
        : getSelectOptions(kanbanField.options)
    const known = new Set(choices.map(({ id }) => id))
    for (const { values, count } of recordGroupsQuery.groups ?? []) {
      const first = values?.[0]
      const key = typeof first === 'string' && known.has(first) ? first : ''
      kanbanCounts.set(key, (kanbanCounts.get(key) ?? 0) + count)
    }
  }
  const summaryQuery = useRecordSummaries(activeTableId, {
    columns: visibleSettings.summaries ?? [],
    filter: viewFilter,
    search: searchTerm || undefined,
    searchFieldIds: searchTerm ? columns.map((column) => column.id) : undefined,
  })
  const summaryColumns = Object.fromEntries(
    columns.map((column) => {
      const operator = visibleSettings.summaries?.find(
        (item) => item.fieldId === column.id,
      )?.operator
      const value = summaryQuery.data?.[column.id]
      // M7-D08: a footer of a large table is an estimate, "at least", or too slow.
      const kind = (summaryQuery.data?.['_kinds'] as Record<string, string> | undefined)?.[
        column.id
      ]
      const spec: GridSummaryColumn = {
        operator,
        options: summaryOperators(column.type, column.options).map((op) => ({
          operator: op,
          label: summaryLabel(op, t),
        })),
        value:
          kind === 'tooSlow'
            ? '—'
            : typeof value === 'string' || typeof value === 'number'
              ? kind === 'estimate'
                ? fill(t.largeCountAbout, { count: numberToText(value) })
                : kind === 'capped'
                  ? `${numberToText(value)}+`
                  : numberToText(value)
              : undefined,
      }
      return [column.id, spec]
    }),
  )
  const rowHeight = viewConfig.rowHeight ?? 'medium'
  const frozenCount = Math.min(
    columns.length,
    viewConfig.columns?.frozen ?? (columns[0]?.isPrimary ? 1 : 0),
  )

  const updateGridView = useCallback(
    (edit: (config: GridViewConfig) => GridViewConfig, showError = true) => {
      if (!activeView || activeView.locked || !activeTableId) return
      const viewId = activeView.id
      const write = viewWrites.current.then(async () => {
        const table = queryClient.getQueryData<Table>(keys.table(activeTableId))
        const current = table?.views?.find((view) => view.id === viewId)
        if (!current || current.locked) return
        const saved = (current.config ?? {}) as GridViewConfig
        const currentFields = table?.fields ?? []
        const attachment = (id?: string) =>
          currentFields.some((field) => field.id === id && field.type === 'attachment')
            ? id
            : undefined
        await updateView.mutateAsync({
          viewId,
          config: edit({
            ...visualConfig(saved, currentFields),
            kanban:
              saved.kanban &&
              currentFields.some(
                (field) =>
                  field.id === saved.kanban?.stackFieldId &&
                  (field.type === 'singleSelect' || field.type === 'collaborator'),
              )
                ? { ...saved.kanban, coverFieldId: attachment(saved.kanban.coverFieldId) }
                : undefined,
            gallery: saved.gallery
              ? { ...saved.gallery, coverFieldId: attachment(saved.gallery.coverFieldId) }
              : undefined,
            calendar:
              saved.calendar &&
              currentFields.some(
                (field) => field.id === saved.calendar?.startFieldId && isCalendarField(field),
              )
                ? {
                    ...saved.calendar,
                    endFieldId: currentFields.some(
                      (field) => field.id === saved.calendar?.endFieldId && isCalendarField(field),
                    )
                      ? saved.calendar.endFieldId
                      : undefined,
                  }
                : undefined,
            form: saved.form ? pruneFormSettings(saved.form, currentFields) : undefined,
            filter: pruneFilter(saved.filter, currentFields),
            sorts: saved.sorts?.filter((sort) =>
              currentFields.some((field) => field.id === sort.fieldId && field.sortable),
            ),
            groups: saved.groups?.filter((group) =>
              currentFields.some((field) => field.id === group.fieldId && field.sortable),
            ),
          }),
        })
      })
      viewWrites.current = write.catch((err) => {
        if (showError) notify(describeError(err), 'error')
      })
      return write
    },
    [activeTableId, activeView, queryClient, updateView, notify],
  )

  const updateLayout = (columnChanges?: { frozen: number }, height?: RowHeight) => {
    updateGridView((config) => ({
      ...config,
      ...(columnChanges ? { columns: { ...config.columns, ...columnChanges } } : {}),
      ...(height ? { rowHeight: height } : {}),
    }))
  }

  const rows = useMemo<GridRow[]>(() => {
    const pages = recordsQuery.data?.pages ?? []
    return pages.flatMap((page) =>
      (page.records ?? []).map((record) => ({
        id: record.id,
        values: showMasks(record.values ?? {}),
        rowColor: record.rowColor,
        cellColors: record.cellColors,
        evaluationErrors: record.errors,
      })),
    )
  }, [recordsQuery.data?.pages])

  const recordIndex = recordId ? rows.findIndex(({ id }) => id === recordId) : -1
  const loadMoreRecords = () => {
    if (recordsQuery.hasNextPage && !recordsQuery.isFetchingNextPage)
      void recordsQuery.fetchNextPage()
  }
  const storeViewScroll = (position: { left: number; top: number }) => {
    if (viewportKey) saveViewState(viewportKey, 'scroll', scrollParam(position), linkedScroll)
  }
  const openedRecord = missing(recordQuery.error)
    ? undefined
    : recordQuery.data
      ? {
          id: recordQuery.data.id,
          values: showMasks(recordQuery.data.values ?? {}),
          evaluationErrors: recordQuery.data.errors,
        }
      : rows[recordIndex]

  // What linked records are called, and who claims them in a one-to-many
  // link. The columns the grid and the drawer show carry the labels.
  const labelRecords = useMemo(() => [...rows, recordQuery.data], [rows, recordQuery.data])
  const linkLabels = useLinkLabels({
    tableId: activeTableId,
    fields: orderedFields,
    records: labelRecords,
    untitled: t.viewUntitled,
    users: members,
  })
  const linkClaims = useLinkClaims(activeTableId, orderedFields)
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
  const displayWritableColumns = useMemo(
    () => displayColumns.filter((column) => !column.readOnly),
    [displayColumns],
  )
  const linkEditorLabels = useMemo<LinkEditorLabels>(
    () => ({
      dialog: (column) => fill(t.linkDialog, { column }),
      search: t.linkSearch,
      placeholder: t.linkSearchPlaceholder,
      loading: t.loading,
      empty: t.linkEmpty,
      more: t.linkMore,
      failed: t.linkFailed,
      create: (name) => fill(t.linkCreate, { name }),
      creating: t.linkCreating,
      createFailed: t.linkCreateFailed,
      unlink: (name) => fill(t.linkUnlink, { name }),
      unlinkAll: t.linkUnlinkAll,
      done: t.doneSelectCell,
      add: t.linkAdd,
      none: t.linkNone,
      claimed: t.linkClaimed,
      self: t.linkSelf,
      limit: t.linkLimit,
    }),
    [t],
  )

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

  const openView = (id: string) => {
    if (!activeTableId || id === viewId) return
    void navigate({
      to: '/bases/$baseId/tables/$tableId/views/$viewId',
      params: { baseId, tableId: activeTableId, viewId: id },
      search: {},
    })
  }

  const moveView = async (view: View, offset: number) => {
    const group = (tableViews ?? []).filter(({ personal }) => personal === view.personal)
    const index = group.findIndex(({ id }) => id === view.id)
    const ids = group.map(({ id }) => id)
    const adjacent = ids[index + offset]
    if (index < 0 || !adjacent) return
    ids[index] = adjacent
    ids[index + offset] = view.id
    await manageViews.mutateAsync({ kind: 'reorder', ids, personal: view.personal })
  }

  const trashView = async (id: string) => {
    await manageViews.mutateAsync({ kind: 'trash', viewId: id })
    if (id === activeViewId && activeTableId) {
      const remaining = queryClient.getQueryData<Table>(keys.table(activeTableId))?.views ?? []
      if (remaining[0]) openView(remaining[0].id)
    }
  }

  const writeViewMetadata = async (input: { viewId: string; name?: string; locked?: boolean }) => {
    const result = viewWrites.current.then(() => updateView.mutateAsync(input))
    viewWrites.current = result.then(
      () => undefined,
      () => undefined,
    )
    await result
  }

  const shareView = async (view: View) => {
    if (!activeTableId) return
    const key = viewStateKey(userId ?? '', view.id)
    const current = view.id === activeViewId
    const scroll = readViewState(key, 'scroll', current ? linkedScroll : undefined)
    const selection = current ? [...selectedRows].join(',') : readViewState(key, 'selection')
    const location = router.buildLocation({
      to: '/bases/$baseId/tables/$tableId/views/$viewId',
      params: { baseId, tableId: activeTableId, viewId: view.id },
      search: { scroll, selection: selection || undefined },
    })
    await navigator.clipboard.writeText(new URL(location.href, window.location.origin).href)
    notify(t.viewLinkCopied)
  }

  const publishLink = async (view: View) => {
    if (!window.confirm('Publishing replaces any existing public link. Continue?')) return
    if (view.kind === 'form') {
      const requireSignIn = window.confirm(
        'Require respondents to sign in? Select Cancel to allow anonymous submissions.',
      )
      const cap = window.prompt('Maximum responses (leave empty for no limit):')
      if (cap === null) return
      const responseCap = cap.trim() ? Number(cap) : undefined
      if (responseCap !== undefined && (!Number.isInteger(responseCap) || responseCap < 1))
        throw new Error('Enter a positive response limit.')
      const response = await fetch(`/api/v1/views/${view.id}/form-link`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ requireSignIn, responseCap }),
      })
      if (!response.ok) throw new Error('Could not publish the form.')
      const result = (await response.json()) as { path: string }
      const link = new URL(result.path, window.location.origin).href
      try {
        await navigator.clipboard.writeText(link)
        notify('Form link copied. Any previous form link has been revoked.')
      } catch {
        window.prompt('Copy the form link:', link)
      }
      return
    }
    const password = window.prompt('Optional password for the public link (leave empty for none):')
    if (password === null) return
    const origins = window.prompt(
      'Allowed embed origins, separated by commas (leave empty to disable embedding):',
    )
    if (origins === null) return
    const response = await fetch(`/api/v1/views/${view.id}/link`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        password,
        embedOrigins: origins
          .split(',')
          .map((origin) => origin.trim())
          .filter(Boolean),
      }),
    })
    if (!response.ok) throw new Error('Could not publish the public link.')
    const result = (await response.json()) as { path: string }
    const link = new URL(result.path, window.location.origin).href
    try {
      await navigator.clipboard.writeText(link)
      notify('Public link copied. Any previous public link has been revoked.')
    } catch {
      window.prompt('Copy the public link:', link)
    }
  }

  const revokeLink = async (view: View) => {
    if (!window.confirm('Revoke the public link for this view?')) return
    const response = await fetch(
      `/api/v1/views/${view.id}/${view.kind === 'form' ? 'form-link' : 'link'}`,
      { method: 'DELETE', credentials: 'same-origin' },
    )
    if (!response.ok) throw new Error('Could not revoke the public link.')
    notify('Public link revoked.')
  }

  const openNextRecord = async () => {
    const next = rows[recordIndex + 1]
    if (next) {
      openRecord(next.id)
      return
    }
    const href = router.state.location.href
    const result = await recordsQuery.fetchNextPage({ cancelRefetch: false })
    if (router.state.location.href !== href) return
    if (result.isFetchNextPageError) {
      notify(describeError(result.error), 'error')
      return
    }
    const loaded = result.data?.pages.flatMap((page) => page.records ?? []) ?? []
    const index = loaded.findIndex(({ id }) => id === recordId)
    if (index >= 0 && loaded[index + 1]) openRecord(loaded[index + 1]?.id)
  }

  const grouped = useMemo(
    () =>
      groupRows(
        rows,
        viewGroups.flatMap(({ fieldId }) => {
          const field = allColumns.find((column) => column.id === fieldId)
          return field ? [field] : []
        }),
        collapsedState.viewId === activeView?.id ? collapsedState.ids : new Set(),
        recordGroupsQuery.groups ?? [],
        t.gridGroupEmpty,
        membersQuery.data ?? undefined,
      ),
    [
      rows,
      viewGroups,
      allColumns,
      activeView?.id,
      collapsedState,
      recordGroupsQuery.groups,
      t.gridGroupEmpty,
      membersQuery.data,
    ],
  )

  const groupLabels = useMemo<GridGroupLabels>(
    () => ({
      toggle: (field, value, collapsed) =>
        fill(collapsed ? t.gridGroupExpand : t.gridGroupCollapse, { field, value }),
      count: (count, loadedOnly) =>
        fill(loadedOnly ? t.gridGroupLoadedCount : t.gridGroupCount, { count }),
      add: (field, value) => fill(t.gridGroupAddRecord, { field, value }),
    }),
    [t],
  )
  const a11yLabels = useMemo<GridA11yLabels>(
    () => ({
      cellUpdated: (column, row, value) =>
        fill(t.a11yCellUpdated, { column, row, value: value || t.a11yEmptyCell }),
      cellsUpdated: (count) => fill(t.a11yCellsUpdated, { count }),
      recordsChanged: (added, updated, removed) =>
        fill(t.a11yRecordsChanged, {
          changes: [
            added ? fill(t.a11yAdded, { count: added }) : '',
            updated ? fill(t.a11yUpdated, { count: updated }) : '',
            removed ? fill(t.a11yRemoved, { count: removed }) : '',
          ]
            .filter(Boolean)
            .join(', '),
        }),
      showing: (from, to, total) => fill(t.a11yShowing, { from, to, total }),
      pageStatus: (page, pages) => fill(t.a11yPageStatus, { page, pages }),
      previousPage: t.a11yPreviousPage,
      nextPage: t.a11yNextPage,
      pagination: t.a11yPages,
      selectRow: (row) => fill(t.a11ySelectRow, { row }),
      selectAll: t.a11ySelectAll,
      empty: t.a11yEmptyCell,
      checked: t.a11yChecked,
      unchecked: t.a11yUnchecked,
      actions: t.a11yActions,
      filled: (count) => fill(t.a11yFilled, { count }),
      columnMoved: (column, position, total) =>
        fill(t.a11yColumnMoved, { column, position, total }),
      moveColumnLeft: (column) => `${t.fieldMoveLeft}: ${column}`,
      moveColumnRight: (column) => `${t.fieldMoveRight}: ${column}`,
    }),
    [t],
  )
  const changeCollapsed = (change: (ids: Set<string>) => Set<string>) => {
    const viewId = activeView?.id
    setCollapsedState((previous) => ({
      viewId,
      ids: change(new Set(previous.viewId === viewId ? previous.ids : [])),
    }))
  }
  const toggleGroup = (id: string) =>
    changeCollapsed((ids) => {
      if (ids.has(id)) ids.delete(id)
      else ids.add(id)
      return ids
    })
  const addToGroup = (groupId: string) => {
    const values = grouped.values.get(groupId)
    if (!activeTableId || !values) return
    void recordEdits.insert([values]).then(
      () => notify(t.recordAdded),
      (error) => notify(describeError(error), 'error'),
    )
  }

  const bulkRows = useMemo(
    () => rows.filter((row) => selectedRows.has(row.id)),
    [rows, selectedRows],
  )
  const totalCount = recordsQuery.data?.pages[0]?.total
  // M7-D08: on a large table a count is an estimate or stops at a cap.
  const countKind = recordsQuery.data?.pages[0]?.countKind as CountKind | undefined
  const aboutText = (count: string) => fill(t.largeCountAbout, { count })
  const totalText =
    totalCount !== undefined && countKind && countKind !== 'exact'
      ? formatCount(totalCount, countKind, locale, aboutText)
      : undefined
  const totalTitle =
    countKind === 'estimate'
      ? t.largeCountEstimateTitle
      : countKind === 'capped'
        ? t.largeCountCappedTitle
        : undefined
  const [selectedByFilter, setSelectedByFilter] = useState(false)
  const [bulkJobId, setBulkJobId] = useState<string>()
  const startBulk = useStartBulk(activeTableId ?? '')
  const allLoadedSelected = rows.length > 0 && selectedRows.size === rows.length
  useEffect(() => {
    if (!allLoadedSelected) setSelectedByFilter(false)
  }, [allLoadedSelected])
  const offerSelectAll = canWrite && allLoadedSelected && Boolean(recordsQuery.hasNextPage)
  const bulkByFilter = selectedByFilter && allLoadedSelected
  const matchingText = totalText ?? (totalCount ?? rows.length).toLocaleString(locale)
  const startFilterJob = async (kind: 'update' | 'delete', values?: Record<string, unknown>) => {
    if (!activeTableId) return
    const job = await startBulk.mutateAsync({
      kind,
      filter: viewFilter,
      search: searchTerm || undefined,
      searchFieldIds: searchTerm ? columns.map((column) => column.id) : undefined,
      values,
    })
    setBulkJobId(job.id)
    setSelectedRows(new Set())
    setSelectedByFilter(false)
    notify(t.largeBulkStarted, 'info')
  }

  const handleCommitCells = (edits: GridCellEdit[]) => {
    void recordEdits.edit(edits).catch((err) => notify(describeError(err), 'error'))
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

  const refreshAttachments = async ({ tableId, recordId }: AttachmentCellPath) => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.records(tableId) }),
      queryClient.invalidateQueries({ queryKey: keys.record(tableId, recordId) }),
      queryClient.invalidateQueries({ queryKey: keys.groups(tableId) }),
      queryClient.invalidateQueries({ queryKey: keys.summaries(tableId) }),
    ])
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

  const renderCover = (row: GridRow, field: GridColumn | undefined, fit?: GalleryFit) =>
    activeTableId && field ? (
      <AttachmentCover
        path={{ tableId: activeTableId, recordId: row.id, fieldId: field.id }}
        value={row.values[field.id]}
        fit={fit}
      />
    ) : null

  const moveCalendarRecord = (row: GridRow, days: number) => {
    if (!calendarStartField) return
    const changes = [calendarStartField, calendarEndField].flatMap((field) => {
      if (!field) return []
      const value = shiftEventDate(row.values[field.id], field, days)
      return value ? [{ rowId: row.id, columnId: field.id, value }] : []
    })
    handleCommitCells(changes)
  }

  const handlePasteNewRows = (rows: Record<string, unknown>[]) => {
    void recordEdits.insert(rows).catch((err) => notify(describeError(err), 'error'))
  }

  const cellErrors = new Map<string, GridCellSaveError>()
  for (const failure of recordEdits.failures) {
    for (const edit of failure.edits) {
      cellErrors.set(cellKey(edit), {
        message: failure.message,
        value: edit.value,
        retry: () => handleCommitCells(failure.edits),
        revert: () => recordEdits.revert(failure),
      })
    }
  }
  const activeFailedEdit = recordEdits.failures.at(-1)

  const handleClipboardError = (error: GridClipboardError) =>
    notify(
      error.kind === 'doesNotFit'
        ? t.gridPasteDoesNotFit
        : fill(t.gridPasteInvalid, { field: error.column }),
      'error',
    )

  const handleCreateSelectOption = async (
    fieldId: string,
    name: string,
  ): Promise<SelectOption | null> => {
    const field = tableQuery.data?.fields?.find((item) => item.id === fieldId)
    if (!canManageOptions || !field || field.readOnly) return null
    const options = getSelectOptions(field.options)
    try {
      const updated = await addSelectOption.mutateAsync({
        fieldId,
        name,
        color: selectColorFor(options.length),
      })
      return getSelectOptions(updated.options).at(-1) ?? null
    } catch (err) {
      notify(describeError(err), 'error')
      return null
    }
  }

  /** The table a link field points at, with the field its records are shown by. */
  const linkTarget = useCallback(
    async (columnId: string) => {
      const field = tableQuery.data?.fields?.find((item) => item.id === columnId)
      const link = linkOptionsOf(field)
      if (!link) return undefined
      const table = await queryClient.fetchQuery({
        ...tableOptions(link.targetTableId),
        staleTime: 30_000,
      })
      return { link, table, primary: primaryField(table) }
    },
    [queryClient, tableQuery.data],
  )

  /** Who holds which record through a one-to-many field, as far as the page knows. */
  const claimsFor = useCallback(
    async (columnId: string) => {
      const tableId = activeTableId ?? ''
      const known = linkClaims[columnId]
      // The records the grid has loaded are the newest word on their own links.
      const loaded = queryClient
        .getQueriesData<InfiniteData<RecordsPage, string>>({ queryKey: keys.records(tableId) })
        .flatMap(([, pages]) => pages?.pages.flatMap((page) => page.records ?? []) ?? [])
      const loadedIds = new Set(loaded.map(({ id }) => id))
      const merged = new Map<string, string[]>()
      for (const [target, sources] of known ?? []) {
        const kept = sources.filter((sourceId) => !loadedIds.has(sourceId))
        if (kept.length > 0) merged.set(target, kept)
      }
      mergeClaims(merged, collectLinkClaims(loaded, columnId))
      if (!known) {
        mergeClaims(
          merged,
          await queryClient.fetchQuery(linkClaimsOptions(tableId, columnId, 'oneToMany')),
        )
      }
      return merged
    },
    [queryClient, linkClaims, activeTableId],
  )

  const handleSearchLinkRecords = useCallback(
    async (columnId: string, query: string): Promise<LinkRecordPage> => {
      const target = await linkTarget(columnId)
      if (!target?.primary) return { records: [] }
      const page = await searchLinkRecords(queryClient, {
        tableId: target.link.targetTableId,
        fieldId: target.primary.id,
        query,
      })
      const claims = target.link.relation === 'oneToMany' ? await claimsFor(columnId) : undefined
      return {
        more: Boolean(page.nextCursor),
        records: (page.records ?? []).map((record) => {
          const label = recordLabel(record, target.primary, t.viewUntitled, members)
          rememberLinkLabel(queryClient, target.link.targetTableId, record.id, label)
          return { id: record.id, label, claimedBy: claims?.get(record.id) }
        }),
      }
    },
    [queryClient, t.viewUntitled, members, linkTarget, claimsFor],
  )

  const handleCreateLinkRecord = useCallback(
    async (columnId: string, text: string): Promise<LinkRecord | null> => {
      const target = await linkTarget(columnId)
      if (!target?.primary || !canManageOptions) return null
      let value: unknown
      try {
        value = parseClipboardCell(text, fieldColumn(target.primary), members)
      } catch {
        return null
      }
      if (value === null) return null
      try {
        const [record] = await createLinkRecords(queryClient, target.link.targetTableId, {
          [target.primary.id]: value,
        })
        if (!record) return null
        const label = recordLabel(record, target.primary, t.viewUntitled, members)
        rememberLinkLabel(queryClient, target.link.targetTableId, record.id, label)
        return { id: record.id, label }
      } catch (err) {
        notify(describeError(err), 'error')
        return null
      }
    },
    [queryClient, t.viewUntitled, members, canManageOptions, notify, linkTarget],
  )

  const handleMergeSelectOptions = async (
    sourceOptionIds: string[],
    targetOptionId: string,
    expectedOptions: Record<string, unknown> | undefined,
  ): Promise<Record<string, unknown>> => {
    if (!editingField || !canManageOptions) throw new Error(t.optionsMergeFailed)
    try {
      const updated = await mergeSelectOptions.mutateAsync({
        fieldId: editingField.id,
        sourceOptionIds,
        targetOptionId,
        expectedOptions,
      })
      notify(t.optionsMerged)
      return updated.options as Record<string, unknown>
    } catch (err) {
      notify(describeError(err), 'error')
      throw err
    }
  }

  const handleAddRow = () => {
    if (!activeTableId || recordEdits.creating || isForm || !canWrite) return
    void recordEdits.insert([{}]).then(
      () => notify(t.recordAdded),
      (err) => notify(describeError(err), 'error'),
    )
  }

  const moveHistory = (redo: boolean) => {
    void recordEdits.move(redo).catch((err) => notify(describeError(err), 'error'))
  }

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        e.defaultPrevented ||
        tableModalOpen ||
        fieldModalOpen ||
        transferModal !== null ||
        isEditableElement(e.target)
      )
        return
      if (e.key.toLowerCase() === 'z' && (e.metaKey || e.ctrlKey) && !e.altKey) {
        if (!recordEdits.saving && !(e.shiftKey ? recordEdits.canRedo : recordEdits.canUndo)) return
        e.preventDefault()
        moveHistory(e.shiftKey)
      } else if (e.key === 'Enter' && e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        // Grid cells have already handled Shift+Enter.
        e.preventDefault()
        handleAddRow()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  })

  const handleDeleteSelected = async () => {
    if (!activeTableId || bulkRows.length === 0) return
    await recordEdits.discard(bulkRows.map(({ id }) => id))
    setSelectedRows(new Set())
    notify(t.recordsDeleted, 'info')
  }

  const handleDuplicateSelected = async () => {
    if (!activeTableId || bulkRows.length === 0) return
    await recordEdits.insert(
      bulkRows.map((row) =>
        Object.fromEntries(
          writableColumns.flatMap(({ id, link }) =>
            // A one-to-many link would be claimed twice, which the server refuses.
            link?.relation === 'oneToMany' || !Object.hasOwn(row.values, id)
              ? []
              : [[id, row.values[id]]],
          ),
        ),
      ),
    )
    notify(t.gridBulkDuplicated)
  }

  const handleColumnResize = (columnId: string, width: number) => {
    updateGridView((config) => ({
      ...config,
      columns: { ...config.columns, sizes: { ...config.columns?.sizes, [columnId]: width } },
    }))
  }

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

  // The actions of the table that is open. They change the tables on the
  // server and then take the page where the change leads. A refusal is thrown
  // to the dialog, which stays open and says what the server said.
  const renameActiveTable = async (name: string) => {
    if (!activeTableId) return
    await manageTables.mutateAsync({ kind: 'rename', tableId: activeTableId, name })
    notify(t.tableRenamed)
  }

  const duplicateActiveTable = async (name: string | undefined, includeRecords: boolean) => {
    if (!activeTableId) return
    const copy = await manageTables.mutateAsync({
      kind: 'duplicate',
      tableId: activeTableId,
      name,
      includeRecords,
    })
    notify(t.tableDuplicated)
    if (copy) {
      await navigate({
        to: '/bases/$baseId/tables/$tableId',
        params: { baseId, tableId: copy.id },
      })
    }
  }

  const trashActiveTable = async () => {
    if (!activeTableId) return
    await manageTables.mutateAsync({ kind: 'trash', tableId: activeTableId })
    notify(t.tableTrashed, 'info')
    // Open the next table of the base, or the overview when this was the last.
    const next = (tables.data ?? []).find((tbl) => tbl.id !== activeTableId)
    if (next) {
      await navigate({ to: '/bases/$baseId/tables/$tableId', params: { baseId, tableId: next.id } })
    } else {
      await navigate({ to: '/bases/$baseId', params: { baseId } })
    }
  }

  const handleColumnReorder = (orderedVisibleIds: string[]) => {
    const visible = new Set(orderedVisibleIds)
    const hiddenTail = orderedFields.filter((field) => !visible.has(field.id)).map(({ id }) => id)
    updateGridView((config) => ({
      ...config,
      columns: { ...config.columns, order: [...orderedVisibleIds, ...hiddenTail] },
    }))
  }

  // Moving a column from its menu is the single-pointer alternative to dragging.
  const headerFieldIndex = displayVisibleColumns.findIndex(
    (c) => c.id === headerMenuState?.field.id,
  )
  const canReorderColumns = Boolean(activeView && !activeView.locked && !updateView.isPending)
  const canMoveHeaderField = (delta: -1 | 1) =>
    canReorderColumns &&
    headerFieldIndex >= 0 &&
    headerFieldIndex + delta >= 0 &&
    headerFieldIndex + delta < displayVisibleColumns.length
  const moveHeaderField = (delta: -1 | 1) => () => {
    const ids = displayVisibleColumns.map((c) => c.id)
    const [moved] = ids.splice(headerFieldIndex, 1)
    if (!moved) return
    ids.splice(headerFieldIndex + delta, 0, moved)
    handleColumnReorder(ids)
  }

  const handleHeaderMenu = useCallback((column: GridColumn, anchorRect: DOMRect) => {
    setHeaderMenuState({
      field: {
        id: column.id,
        name: column.name,
        type: column.type,
        description: column.description,
        required: column.required,
        unique: column.unique,
        isPrimary: column.isPrimary,
        readOnly: column.readOnly,
        converting: column.converting ? { label: column.converting.label } : undefined,
      },
      anchorRect,
    })
  }, [])

  const handleHideField = (field: FieldHeaderMenuField) => {
    updateGridView((config) => ({
      ...config,
      columns: {
        ...config.columns,
        hidden: [...new Set([...(config.columns?.hidden ?? []), field.id])],
      },
    }))
  }

  const handleOrganize = (query: { filter?: Filter; search?: string }) => {
    updateGridView((config) => ({ ...config, ...query }))
  }

  const handleDuplicateField = useCallback(
    (field: FieldHeaderMenuField) => {
      duplicateField.mutate(
        { fieldId: field.id, copyValues: true },
        {
          onSuccess: () => notify(t.fieldDuplicated),
          onError: (err) => notify(describeError(err), 'error'),
        },
      )
    },
    [duplicateField, notify, t.fieldDuplicated],
  )

  // Trashing a field asks first and shows what depends on it: a field that
  // is read cannot be trashed (docs/DEPENDENCIES.md §3).
  const handleTrashField = useCallback((field: FieldHeaderMenuField) => {
    setTrashFieldRequest(field)
  }, [])

  const confirmTrashField = useCallback(() => {
    const field = trashFieldRequest
    if (!field) return
    changeField.remove.mutate(field.id, {
      onSuccess: () => {
        setTrashFieldRequest(null)
        notify(t.fieldTrashed, 'info')
      },
      onError: (err) => notify(describeError(err), 'error'),
    })
  }, [changeField.remove, notify, t.fieldTrashed, trashFieldRequest])

  const handleCancelConversion = useCallback(
    (field: FieldHeaderMenuField) => {
      fieldConversion.cancel.mutate(field.id, {
        onSuccess: () => notify(t.fieldConversionCancelled, 'info'),
        onError: (err) => notify(describeError(err), 'error'),
      })
    },
    [fieldConversion.cancel, notify, t.fieldConversionCancelled],
  )

  const handleFieldModalSubmit = async (payload: FieldModalSubmit) => {
    if (!activeTableId || !fieldModalState) return
    try {
      if (fieldModalState.mode === 'create') {
        await createField.mutateAsync({
          name: payload.name,
          type: payload.type,
          description: payload.description || undefined,
          options: payload.options,
          required: payload.required || undefined,
          unique: payload.unique || undefined,
          defaultValue: payload.defaultValue,
        })
        setFieldModalState(null)
        notify(t.fieldAdded)
      } else {
        await changeField.change.mutateAsync({
          fieldId: fieldModalState.field.id,
          name: payload.name,
          description: payload.description,
          options: payload.options,
          expectedOptions: payload.expectedOptions,
          required: payload.required,
          unique: payload.unique,
          defaultValue: payload.defaultValue,
          clearDefault: payload.clearDefault,
        })
        setFieldModalState(null)
        notify(t.fieldUpdated)
      }
    } catch {
      // Displayed via mutation error.
    }
  }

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
        void navigate({
          to: '/bases/$baseId/tables/$tableId',
          params: { baseId, tableId: tbl.id },
        })
      },
    })),
    ...(canEditSchema
      ? [
          {
            id: 'action:new-table',
            label: t.newTable,
            group: t.tables,
            onSelect: () => setTableModalOpen(true),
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
            onSelect: handleAddRow,
          },
        ]
      : []),
    ...(activeTableId && canEditSchema
      ? [
          {
            id: 'action:add-field',
            label: t.addField,
            group: tableQuery.data?.name ?? t.tables,
            onSelect: () => setFieldModalState({ mode: 'create' }),
          },
        ]
      : []),
  ]

  const collectionProps = {
    name: activeView?.name ?? t.kindView,
    primary: displayColumns.find((column) => column.isPrimary),
    fields: displayVisibleColumns,
    users: membersQuery.data ?? undefined,
    onOpen: openRecord,
    onAdd: canWrite ? () => addAndOpenRecord({}) : undefined,
    initialScroll,
    onScroll: storeViewScroll,
    hasMore: Boolean(recordsQuery.hasNextPage),
    loadingMore: recordsQuery.isFetchingNextPage,
    onLoadMore: loadMoreRecords,
  }

  const isSaving = recordEdits.saving || updateView.isPending

  return (
    <AppShell workspaceId={workspaceId} searchBaseId={baseId} extraCommands={extraCommands}>
      {/* Table Tab Bar */}
      <div className="flex h-10 shrink-0 items-stretch justify-between gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3">
        <nav aria-label={t.tables} className="flex min-w-0 items-stretch gap-0.5 overflow-x-auto">
          {base ? (
            <Link
              to="/bases/$baseId"
              params={{ baseId }}
              title={t.baseOverviewTitle}
              className="mr-2 flex shrink-0 items-center gap-2 rounded-md pr-2 border-r border-[var(--db-border-subtle)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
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
            </Link>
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
            {canEditSchema ? (
              <button
                type="button"
                onClick={() => setTableModalOpen(true)}
                aria-label={t.newTable}
                title={t.newTable}
                className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            ) : null}
          </div>
        </nav>

        <div className="flex shrink-0 items-center gap-2">
          {permissions.readOnly ? (
            <span
              title={t.readOnlyHint}
              className="inline-flex items-center gap-1 rounded-full bg-[var(--db-surface-muted)] px-2.5 py-1 text-[11px] font-medium text-[var(--db-text-muted)]"
            >
              <Eye aria-hidden="true" className="h-3 w-3" />
              {permissions.can('comments.write') ? t.commentOnlyBadge : t.readOnlyBadge}
            </span>
          ) : null}
          {permissions.can('members.manage') ? (
            <button
              type="button"
              onClick={() => setPermissionsOpen(true)}
              aria-label={t.permissions}
              title={t.permissions}
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Shield aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          ) : null}
          {permissions.can('members.manage') ? (
            <PermissionsModal
              open={permissionsOpen}
              onClose={() => setPermissionsOpen(false)}
              baseId={baseId}
              baseName={base?.name ?? ''}
            />
          ) : null}
          {permissions.can('members.manage') ? (
            <>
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
          <PersonalHiddenNotice count={tableQuery.data?.hiddenPersonalFields} />
          {activeTableId && tableQuery.data && canEditSchema ? (
            <TableActions
              layout="menu"
              tableId={activeTableId}
              name={tableQuery.data.name}
              baseId={tableQuery.data.baseId} // M7-D14
              storageKind={tableQuery.data.storage.kind} // M7-D14
              pending={manageTables.isPending}
              onRename={renameActiveTable}
              onDuplicate={duplicateActiveTable}
              onTrash={trashActiveTable}
            />
          ) : null}
          {presence.length > 0 ? (
            <output aria-label={t.viewingNow} className="flex items-center -space-x-1.5">
              {presence.slice(0, 5).map((user, index) => (
                <span
                  key={user.id}
                  role="img"
                  aria-label={user.name}
                  title={user.name}
                  className="flex size-7 items-center justify-center rounded-full border-2 border-[var(--db-surface-subtle)] text-[10px] font-semibold text-white"
                  style={{ backgroundColor: selectColorFor(index) }}
                >
                  {user.name
                    .trim()
                    .split(/\s+/)
                    .slice(0, 2)
                    .map((part) => Array.from(part)[0])
                    .join('')
                    .toLocaleUpperCase()}
                </span>
              ))}
              {presence.length > 5 ? (
                <span
                  className="flex size-7 items-center justify-center rounded-full border-2 border-[var(--db-surface-subtle)] bg-[var(--db-surface-muted)] text-[10px] text-[var(--db-text)]"
                  title={presence
                    .slice(5)
                    .map(({ name }) => name)
                    .join(', ')}
                >
                  +{presence.length - 5}
                </span>
              ) : null}
            </output>
          ) : null}
        </div>
      </div>

      {/* View Toolbar */}
      <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <ViewSwitcher
            key={activeTableId}
            selected={activeView}
            views={tableViews ?? []}
            pending={!activeTableId || !tableQuery.data || manageViews.isPending}
            onSelect={openView}
            onCreate={async (name, type, personal) => {
              const view = await manageViews.mutateAsync({ kind: 'create', name, type, personal })
              if (view) openView(view.id)
            }}
            onRename={async (id, name) => {
              await writeViewMetadata({ viewId: id, name })
            }}
            onDuplicate={async (id, name) => {
              const view = await manageViews.mutateAsync({ kind: 'duplicate', viewId: id, name })
              if (view) openView(view.id)
            }}
            onMove={moveView}
            onTrash={trashView}
            onLock={(view) => writeViewMetadata({ viewId: view.id, locked: !view.locked })}
            onShare={shareView}
            onPublishLink={publishLink}
            onRevokeLink={revokeLink}
            canEditShared={canEditViews}
            canShare={permissions.can('share.manage')}
          />

          <div aria-hidden="true" className="h-4 w-px bg-[var(--db-border-subtle)]" />

          {!isForm && canWrite ? (
            <button
              type="button"
              data-toolbar-add-record="true"
              onClick={handleAddRow}
              disabled={!activeTableId || recordEdits.creating}
              className="inline-flex min-h-8 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-xs font-medium text-[var(--db-accent-text)] shadow-2xs transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              <span>{t.addRecord}</span>
              <kbd className="ml-0.5 hidden rounded bg-white/20 px-1 py-0.5 font-sans text-[10px] leading-none sm:inline">
                ⇧↵
              </kbd>
            </button>
          ) : null}

          {canEditSchema ? (
            <button
              type="button"
              onClick={() => setFieldModalState({ mode: 'create' })}
              disabled={!activeTableId}
              className="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Columns3 aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
              <span>{t.addField}</span>
            </button>
          ) : null}

          {showsGrid ? (
            <>
              <label className="flex items-center gap-1.5 rounded-lg border border-[var(--db-border)] px-2.5 text-xs text-[var(--db-text-muted)]">
                <span>{t.gridRowHeight}</span>
                <select
                  className="min-h-8 font-medium text-[var(--db-text)] outline-[var(--db-accent)] disabled:opacity-60"
                  disabled={!activeView || activeView.locked || updateView.isPending}
                  value={rowHeight}
                  onChange={(e) => updateLayout(undefined, e.target.value as RowHeight)}
                >
                  <option value="short">{t.gridRowHeightShort}</option>
                  <option value="medium">{t.gridRowHeightMedium}</option>
                  <option value="tall">{t.gridRowHeightTall}</option>
                  <option value="extraTall">{t.gridRowHeightExtraTall}</option>
                </select>
              </label>
              <label className="flex items-center gap-1.5 rounded-lg border border-[var(--db-border)] px-2.5 text-xs text-[var(--db-text-muted)]">
                <span>{t.gridFrozenColumns}</span>
                <select
                  className="min-h-8 font-medium text-[var(--db-text)] outline-[var(--db-accent)] disabled:opacity-60"
                  disabled={!activeView || activeView.locked || updateView.isPending}
                  value={frozenCount}
                  onChange={(e) => updateLayout({ frozen: Number(e.target.value) })}
                >
                  <option value={0}>0</option>
                  {columns.map(({ id }, index) => (
                    <option key={id} value={index + 1}>
                      {index + 1}
                    </option>
                  ))}
                </select>
              </label>
            </>
          ) : null}

          {activeView && !isForm ? (
            <GridOrganizeToolbar
              key={activeView.id}
              locked={activeView.locked}
              showGrouping={supportsGrouping}
              fields={orderedFields}
              hidden={viewConfig.columns?.hidden ?? []}
              sorts={viewSorts}
              groups={viewGroups}
              colorByFieldId={visibleSettings.colorByFieldId}
              colorRules={visibleSettings.colorRules ?? []}
              onColorByChange={(fieldId) =>
                updateGridView((config) => ({ ...config, colorByFieldId: fieldId }))
              }
              onColorRulesChange={(edit) =>
                updateGridView((config) => ({
                  ...config,
                  colorRules: edit(config.colorRules ?? []),
                }))
              }
              onGroupsChange={(edit) =>
                updateGridView((config) => ({ ...config, groups: edit(config.groups ?? []) }))
              }
              onCollapseAll={() => changeCollapsed(() => new Set(grouped.keys))}
              onExpandAll={() => changeCollapsed(() => new Set())}
              filter={viewFilter}
              aiTableId={activeTableId}
              search={searchTerm}
              findRequest={findRequest.tableId === activeTableId ? findRequest.count : 0}
              users={membersQuery.data ?? undefined}
              onHiddenChange={(edit) =>
                updateGridView((config) => ({
                  ...config,
                  columns: { ...config.columns, hidden: edit(config.columns?.hidden ?? []) },
                }))
              }
              onSortsChange={(edit) =>
                updateGridView((config) => ({ ...config, sorts: edit(config.sorts ?? []) }))
              }
              onFilterChange={(filter) => handleOrganize({ filter })}
              onSearchChange={(search) => {
                if (activeView.locked) setLockedSearch({ viewId: activeView.id, value: search })
                else handleOrganize({ search })
              }}
            />
          ) : null}
        </div>

        <div className="flex items-center gap-2">
          {permissions.can('data.import') ? (
            <button
              type="button"
              disabled={!activeTableId}
              onClick={() => setTransferModal('import')}
              className="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Upload aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
              <span>{t.importAction}</span>
            </button>
          ) : null}
          {!isForm ? (
            <button
              type="button"
              disabled={!activeTableId}
              onClick={() => setTransferModal('export')}
              className="inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
              <span>{t.exportAction}</span>
            </button>
          ) : null}
          <button
            type="button"
            aria-label={t.gridUndo}
            title={t.gridUndo}
            aria-keyshortcuts="Control+Z Meta+Z"
            onClick={() => moveHistory(false)}
            disabled={!recordEdits.canUndo || recordEdits.saving}
            className="inline-flex size-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40"
          >
            <Undo2 aria-hidden="true" size={16} />
          </button>
          <button
            type="button"
            aria-label={t.gridRedo}
            title={t.gridRedo}
            aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z"
            onClick={() => moveHistory(true)}
            disabled={!recordEdits.canRedo || recordEdits.saving}
            className="inline-flex size-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40"
          >
            <Redo2 aria-hidden="true" size={16} />
          </button>
          {showsGrid ? (
            <>
              <button
                type="button"
                aria-label={t.a11yKeyboardHelp}
                title={t.a11yKeyboardHelp}
                aria-keyshortcuts="F1 Control+/"
                onClick={() => setKeyboardHelpOpen(true)}
                className="inline-flex size-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Keyboard aria-hidden="true" size={16} />
              </button>
              <button
                type="button"
                aria-pressed={screenReaderMode}
                aria-label={t.a11yScreenReaderMode}
                title={t.a11yScreenReaderMode}
                onClick={() => setScreenReaderMode(!screenReaderMode)}
                className={`inline-flex size-8 items-center justify-center rounded-md hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
                  screenReaderMode
                    ? 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]'
                    : 'text-[var(--db-text-muted)]'
                }`}
              >
                <Accessibility aria-hidden="true" size={16} />
              </button>
            </>
          ) : null}
          {isSaving ? (
            <span className="text-xs text-[var(--db-text-muted)]" aria-live="polite">
              {t.saving}
            </span>
          ) : null}
        </div>
      </div>

      {offerScreenReaderMode && showsGrid ? (
        <section
          aria-label={t.a11yScreenReaderMode}
          className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-accent-soft)] px-4 py-2 text-xs"
        >
          <span>{t.a11yScreenReaderModeHint}</span>
          <span className="flex gap-2">
            <button
              type="button"
              onClick={() => setScreenReaderMode(true)}
              className="min-h-6 rounded-md bg-[var(--db-accent)] px-3 py-1 font-medium text-[var(--db-accent-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.a11yScreenReaderSwitch}
            </button>
            <button
              type="button"
              onClick={dismissOffer}
              className="min-h-6 rounded-md border border-[var(--db-control-border)] px-3 py-1 font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.close}
            </button>
          </span>
        </section>
      ) : null}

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
              onClick={() => handleCommitCells(activeFailedEdit.edits)}
              className="rounded border border-[var(--db-danger)]/40 px-2 py-0.5 font-medium hover:bg-[var(--db-danger)]/10 focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.retry}
            </button>
            <button
              type="button"
              onClick={() => recordEdits.revert(activeFailedEdit)}
              className="underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
            >
              {t.gridRevert}
            </button>
          </div>
        </div>
      ) : null}

      {/* M7-D08: large-table mode */}
      {bulkJobId && activeTableId ? (
        <BulkJobStatus
          key={bulkJobId}
          tableId={activeTableId}
          jobId={bulkJobId}
          onClose={() => setBulkJobId(undefined)}
        />
      ) : null}
      {offerSelectAll || bulkByFilter ? (
        <SelectAllMatching
          loaded={rows.length}
          totalText={matchingText}
          all={bulkByFilter}
          onSelectAll={() => setSelectedByFilter(true)}
          onClear={() => setSelectedByFilter(false)}
        />
      ) : null}
      {recordGroupsQuery.truncated ? (
        <p role="status" className="border-b border-[var(--db-border)] px-3 py-1 text-xs">
          {fill(t.largeGroupsCut, { limit: recordGroupsQuery.groupLimit.toLocaleString(locale) })}
        </p>
      ) : null}

      {/* Main Grid Area */}
      <div className="relative min-h-0 flex-1">
        {tableQuery.data && viewId && !activeView ? (
          <p role="status" className="p-6 text-sm text-[var(--db-text-muted)]">
            {t.viewUnavailable}
          </p>
        ) : tableQuery.isPending || (activeView && !isForm && recordsQuery.isPending) ? (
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
        ) : tableQuery.error || recordsQuery.error ? (
          <div className="p-6">
            <div
              role="alert"
              className="rounded-xl border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
            >
              {describeError(tableQuery.error ?? recordsQuery.error)}
              {recordsQuery.error instanceof ApiError &&
              recordsQuery.error.type === SLOW_LIST_PROBLEM ? (
                <>
                  {' '}
                  <Link
                    to="/bases/$baseId"
                    params={{ baseId }}
                    className="font-medium underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
                  >
                    {t.largeSlowOpenHealth}
                  </Link>
                </>
              ) : null}
            </div>
            {tableQuery.error && missing(tableQuery.error) ? (
              <p className="mt-3 text-sm text-[var(--db-text-muted)]">
                {t.tableUnavailable}{' '}
                <Link
                  to="/bases/$baseId"
                  params={{ baseId }}
                  className="rounded font-medium text-[var(--db-accent)] underline underline-offset-2 hover:no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                >
                  {t.backToOverview}
                </Link>
              </p>
            ) : null}
          </div>
        ) : isKanban && activeView ? (
          <viewRegistry.kanban
            key={`kanban-${activeViewId}-${linkedScroll ?? ''}`}
            name={activeView.name}
            fields={displayColumns}
            displayFields={displayVisibleColumns}
            groupBy={kanbanField}
            rows={rows}
            users={membersQuery.data ?? undefined}
            counts={kanbanCounts}
            locked={activeView.locked}
            onGroupByChange={(stackFieldId) =>
              updateGridView((config) => ({
                ...config,
                kanban: { ...config.kanban, stackFieldId },
              }))
            }
            onMove={(rowId, value) => {
              if (kanbanField && canWrite)
                handleCommitCells([{ rowId, columnId: kanbanField.id, value }])
            }}
            coverFieldId={kanbanCoverField?.id}
            onCoverChange={(id) => {
              if (kanbanField)
                updateGridView((config) => ({
                  ...config,
                  kanban: { stackFieldId: kanbanField.id, ...config.kanban, coverFieldId: id },
                }))
            }}
            renderCover={(row) => renderCover(row, kanbanCoverField)}
            onAdd={(value) => {
              if (kanbanField) addAndOpenRecord({ [kanbanField.id]: value })
            }}
            onOpen={openRecord}
            initialScroll={initialScroll}
            onScroll={storeViewScroll}
            hasMore={Boolean(recordsQuery.hasNextPage)}
            loadingMore={recordsQuery.isFetchingNextPage}
            onLoadMore={loadMoreRecords}
          />
        ) : isCalendar && activeView ? (
          <viewRegistry.calendar
            key={`calendar-${activeViewId}-${linkedScroll ?? ''}`}
            name={activeView.name}
            rows={rows}
            primary={displayColumns.find((column) => column.isPrimary)}
            availableFields={calendarFields}
            startField={calendarStartField}
            endField={calendarEndField}
            layout={calendarLayout}
            focus={calendarFocus}
            days={visibleCalendarDays}
            locked={activeView.locked}
            onSettingsChange={(calendar) => updateGridView((config) => ({ ...config, calendar }))}
            onFocusChange={(date) => setCalendarPosition({ viewId: activeView.id, date })}
            onAdd={
              canWrite
                ? (date) => {
                    if (calendarStartField)
                      addAndOpenRecord({
                        [calendarStartField.id]: dateValue(dayStart(date), calendarStartField.type),
                      })
                  }
                : undefined
            }
            onOpen={openRecord}
            onMove={moveCalendarRecord}
            initialScroll={initialScroll}
            onScroll={storeViewScroll}
            hasMore={Boolean(recordsQuery.hasNextPage)}
            loadingMore={recordsQuery.isFetchingNextPage}
            onLoadMore={loadMoreRecords}
          />
        ) : isGallery && activeView ? (
          <viewRegistry.gallery
            key={`gallery-${activeViewId}-${linkedScroll ?? ''}`}
            {...collectionProps}
            rows={rows}
            fit={viewConfig.gallery?.fit ?? 'cover'}
            locked={activeView.locked}
            attachmentFields={attachmentColumns}
            coverFieldId={galleryCoverField?.id}
            onFitChange={(fit) =>
              updateGridView((config) => ({ ...config, gallery: { ...config.gallery, fit } }))
            }
            onCoverChange={(id) =>
              updateGridView((config) => ({
                ...config,
                gallery: { fit: 'cover', ...config.gallery, coverFieldId: id },
              }))
            }
            renderCover={(row, fit) => renderCover(row, galleryCoverField, fit)}
          />
        ) : isList && activeView ? (
          <viewRegistry.list
            key={`list-${activeViewId}-${linkedScroll ?? ''}`}
            {...collectionProps}
            rows={grouped.rows}
            headers={grouped.headers}
            labels={groupLabels}
            onToggleGroup={toggleGroup}
            onAddToGroup={addToGroup}
          />
        ) : isChart && activeView && activeTableId ? (
          // M7-D10
          <Suspense fallback={<p className="p-6 text-sm">{t.loading}</p>}>
            <viewRegistry.chart
              key={`chart-${activeView.id}`}
              name={activeView.name}
              tableId={activeTableId}
              viewId={activeView.id}
              fields={displayVisibleColumns}
              config={viewConfig.chart}
              locked={activeView.locked}
              onConfigChange={(chart) => updateGridView((config) => ({ ...config, chart }))}
              onOpen={openRecord}
              filter={viewConfig.filter}
              search={viewConfig.search}
              workspaceTimeZone={session?.workspaces?.find((w) => w.id === workspaceId)?.timeZone} // M7 fix C7
            />
          </Suspense>
        ) : isTree && activeView && activeTableId ? (
          // M7-D11
          <Suspense fallback={<p className="p-6 text-sm">{t.loading}</p>}>
            <viewRegistry.tree
              key={`tree-${activeView.id}`}
              name={activeView.name}
              tableId={activeTableId}
              viewId={activeView.id}
              fields={displayVisibleColumns}
              config={viewConfig.tree}
              locked={activeView.locked}
              onConfigChange={(tree) => updateGridView((config) => ({ ...config, tree }))}
              onOpen={openRecord}
              baseId={baseId}
              filter={viewFilter}
              sorts={recordSorts.length ? recordSorts : undefined}
              users={members}
              canWrite={canWrite}
            />
          </Suspense>
        ) : isNetwork && activeView && activeTableId ? (
          // M7-D11
          <Suspense fallback={<p className="p-6 text-sm">{t.loading}</p>}>
            <viewRegistry.network
              key={`network-${activeView.id}`}
              name={activeView.name}
              tableId={activeTableId}
              viewId={activeView.id}
              fields={displayVisibleColumns}
              config={viewConfig.network}
              locked={activeView.locked}
              onConfigChange={(network) => updateGridView((config) => ({ ...config, network }))}
              onOpen={openRecord}
              baseId={baseId}
              filter={viewFilter}
              search={searchTerm || undefined}
              onOpenIn={(tableId, record) =>
                void navigate({
                  to: '/bases/$baseId/tables/$tableId',
                  params: { baseId, tableId },
                  search: { record },
                })
              }
            />
          </Suspense>
        ) : isForm && activeView && activeTableId ? (
          <viewRegistry.form
            key={`form-${activeView.id}`}
            name={activeView.name}
            fields={allColumns}
            settings={viewConfig.form}
            users={membersQuery.data ?? undefined}
            locked={activeView.locked}
            onConfigure={async (form) => {
              await updateGridView((config) => ({ ...config, form }), false)
            }}
            onCreate={
              canWrite
                ? async (values) => {
                    const [id] = await recordEdits.insert([values], activeView.id)
                    if (!id) throw new Error(t.saveFailed)
                    return id
                  }
                : undefined
            }
            onUpload={(recordId, fieldId, file) =>
              uploadAttachments({ tableId: activeTableId, recordId, fieldId }, [file])
            }
          />
        ) : (
          <>
            {/* M7-D09 */}
            <SearchMatchingHint matching={recordsQuery.data?.pages?.[0]?.matching} />
            <Grid
              key={`grid-${activeViewId}-${linkedScroll ?? ''}`}
              columns={displayVisibleColumns}
              rows={grouped.rows}
              groupHeaders={grouped.headers}
              groupLabels={groupLabels}
              onToggleGroup={toggleGroup}
              onAddToGroup={canWrite ? addToGroup : undefined}
              totalCount={totalCount}
              totalText={totalText}
              totalTitle={totalTitle}
              summaryColumns={summaryColumns}
              summaryLabel={t.gridSummaries}
              summaryControlLabel={(column) => fill(t.gridSummaryFor, { column })}
              onSummaryChange={
                activeView?.locked
                  ? undefined
                  : (fieldId, operator) =>
                      updateGridView((config) => {
                        const summaries = (config.summaries ?? []).filter(
                          (item) => item.fieldId !== fieldId,
                        )
                        return {
                          ...config,
                          summaries: operator ? [...summaries, { fieldId, operator }] : summaries,
                        }
                      })
              }
              rowHeight={ROW_HEIGHTS[rowHeight]}
              frozenColumnCount={frozenCount}
              cellRegistry={cellRegistry}
              users={membersQuery.data ?? undefined}
              selectedRowIds={selectedRows}
              onSelectionChange={setSelectedRows}
              onExpandRecord={openRecord}
              expandRecordLabel={(row) => fill(t.gridDrawerExpand, { row: String(row) })}
              onCommitCell={
                canWrite
                  ? (rowId, columnId, value) => handleCommitCells([{ rowId, columnId, value }])
                  : undefined
              }
              onCommitCells={canWrite ? handleCommitCells : undefined}
              onPasteNewRows={canWrite ? handlePasteNewRows : undefined}
              onUploadFiles={
                canWrite
                  ? (recordId, fieldId, files) => {
                      if (activeTableId)
                        void uploadAttachments(
                          { tableId: activeTableId, recordId, fieldId },
                          files,
                        ).catch((error) => notify(describeError(error), 'error'))
                    }
                  : undefined
              }
              onClipboardError={handleClipboardError}
              newRowPasteHint={t.gridNewRowPasteHint}
              onCreateSelectOption={canManageOptions ? handleCreateSelectOption : undefined}
              selectEditorLabels={selectEditorLabels}
              searchLinkRecords={handleSearchLinkRecords}
              createLinkRecord={canManageOptions ? handleCreateLinkRecord : undefined}
              linkEditorLabels={linkEditorLabels}
              onAddRow={canWrite ? handleAddRow : undefined}
              onAddColumn={canEditSchema ? () => setFieldModalState({ mode: 'create' }) : undefined}
              onColumnResize={activeView?.locked ? undefined : handleColumnResize}
              onColumnReorder={
                activeView && !activeView.locked && !updateView.isPending
                  ? handleColumnReorder
                  : undefined
              }
              onHeaderMenu={canEditSchema || !activeView?.locked ? handleHeaderMenu : undefined}
              cellErrors={cellErrors}
              retrySaveLabel={t.retry}
              revertSaveLabel={t.gridRevert}
              onLoadMore={loadMoreRecords}
              initialScroll={initialScroll}
              onScrollPositionChange={storeViewScroll}
              hasMore={Boolean(recordsQuery.hasNextPage)}
              loadingMore={recordsQuery.isFetchingNextPage}
              ariaLabel={tableQuery.data?.name ?? t.tables}
              searchTerm={searchTerm}
              onFind={() =>
                setFindRequest((current) => ({ tableId: activeTableId, count: current.count + 1 }))
              }
              emptyMessage={
                searchTerm || viewFilter
                  ? t.gridNoMatches
                  : canWrite
                    ? t.noRecords
                    : t.noRecordsReadOnly
              }
              addRowLabel={t.addRecord}
              addRowShortcut="⇧↵"
              addColumnLabel={t.addField}
              recordCountLabel={t.records}
              screenReaderMode={screenReaderMode}
              a11yLabels={a11yLabels}
              onShowKeyboardHelp={() => setKeyboardHelpOpen(true)}
            />
          </>
        )}
        {canWrite ? (
          <RowBulkActions
            key={`bulk-${activeViewId}`}
            rows={bulkRows}
            columns={displayVisibleColumns}
            writableColumns={displayWritableColumns}
            users={membersQuery.data ?? undefined}
            onDelete={handleDeleteSelected}
            onDuplicate={handleDuplicateSelected}
            onApply={recordEdits.edit}
            onClear={() => {
              setSelectedRows(new Set())
              setSelectedByFilter(false)
            }}
            byFilter={
              bulkByFilter
                ? {
                    total: matchingText,
                    onSet: (columnId, value) => startFilterJob('update', { [columnId]: value }),
                    onDelete: () => startFilterJob('delete'),
                  }
                : undefined
            }
          />
        ) : null}
      </div>

      <RecordDrawer
        open={Boolean(recordId && activeViewId)}
        record={openedRecord}
        fields={displayColumns}
        hiddenFields={hiddenFieldIds}
        users={membersQuery.data ?? undefined}
        error={recordQuery.error ? describeError(recordQuery.error) : undefined}
        activity={
          activeTableId && recordId ? (
            <>
              <RecordComments
                tableId={activeTableId}
                recordId={recordId}
                canComment={permissions.can('comments.write')}
                focusId={viewSearch?.comment}
              />
              <RecordHistory
                tableId={activeTableId}
                recordId={recordId}
                fields={displayColumns}
                users={membersQuery.data ?? undefined}
              />
            </>
          ) : undefined
        }
        tableId={activeTableId} // M7-D16
        onOpenRecord={(id) => openRecord(id)}
        onClose={() => openRecord()}
        onPrevious={recordIndex > 0 ? () => openRecord(rows[recordIndex - 1]?.id) : undefined}
        onNext={
          recordIndex >= 0 &&
          (rows[recordIndex + 1] || (recordsQuery.hasNextPage && !recordsQuery.isFetchingNextPage))
            ? () => void openNextRecord()
            : undefined
        }
        renderField={({ field, value }) => {
          if (!activeTableId || !recordId) return null
          const path = { tableId: activeTableId, recordId, fieldId: field.id }
          if (field.type === 'attachment') {
            return (
              <AttachmentField
                name={field.name}
                path={path}
                value={value}
                onUpload={(files) => uploadAttachments(path, files)}
                onChanged={() => void refreshAttachments(path)}
                readOnly={!canWrite}
              />
            )
          }
          // Without write access a link shows as text, like any read-only field.
          if (field.type === 'link' && field.link && canWrite) {
            return (
              <LinkField
                field={field}
                recordId={recordId}
                value={value}
                labels={linkEditorLabels}
                searchLinkRecords={handleSearchLinkRecords}
                createLinkRecord={canManageOptions ? handleCreateLinkRecord : undefined}
                onSave={(ids) =>
                  recordEdits.edit([{ rowId: recordId, columnId: field.id, value: ids }])
                }
              />
            )
          }
          return null
        }}
        onSave={(columnId, value) =>
          recordId ? recordEdits.edit([{ rowId: recordId, columnId, value }]) : Promise.resolve()
        }
      />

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

      <KeyboardHelpModal open={keyboardHelpOpen} onClose={() => setKeyboardHelpOpen(false)} />

      {/* Field header menu */}
      <FieldHeaderMenu
        field={headerMenuState?.field ?? null}
        anchorRect={headerMenuState?.anchorRect ?? null}
        onClose={() => setHeaderMenuState(null)}
        onEdit={
          canEditSchema
            ? (menuField) => {
                const full = tableQuery.data?.fields?.find((f) => f.id === menuField.id)
                if (full) {
                  setFieldModalState({ mode: 'edit', field: full })
                }
              }
            : undefined
        }
        onDuplicate={canEditSchema ? handleDuplicateField : undefined}
        onHide={activeView?.locked ? undefined : handleHideField}
        onTrash={canEditSchema ? handleTrashField : undefined}
        onCancelConversion={canEditSchema ? handleCancelConversion : undefined}
        onMoveLeft={canMoveHeaderField(-1) ? moveHeaderField(-1) : undefined}
        onMoveRight={canMoveHeaderField(1) ? moveHeaderField(1) : undefined}
      />

      {/* Add / Edit field modal */}
      <FieldModal
        key={editingField?.id ?? fieldModalState?.mode ?? 'closed'}
        open={fieldModalOpen}
        mode={fieldModalState?.mode ?? 'create'}
        initialField={initialField}
        linkFields={lookupLinks}
        loadTargetFields={loadLookupFields}
        onMerge={editingField && canManageOptions ? handleMergeSelectOptions : undefined}
        merging={mergeSelectOptions.isPending}
        conversion={
          editingField && canManageOptions
            ? {
                preview: (spec) =>
                  fieldConversion.preview.mutateAsync({ fieldId: editingField.id, ...spec }),
                confirm: async (spec, token) => {
                  const started = await fieldConversion.confirm.mutateAsync({
                    fieldId: editingField.id,
                    ...spec,
                    token,
                  })
                  setFieldModalState((current) =>
                    current?.mode === 'edit' && current.field.id === editingField.id
                      ? null
                      : current,
                  )
                  notify(started.conversion ? t.fieldConversionStarted : t.fieldUpdated)
                },
              }
            : undefined
        }
        users={membersQuery.data ?? undefined}
        fields={tableQuery.data?.fields ?? undefined}
        tables={tables.data ?? undefined}
        tableId={activeTableId}
        dependencyPreview={editingField ? editingImpact : undefined}
        pending={createField.isPending || changeField.change.isPending}
        error={
          fieldModalState?.mode === 'edit'
            ? changeField.change.error
              ? describeError(changeField.change.error)
              : null
            : createField.error
              ? describeError(createField.error)
              : null
        }
        onClose={() => setFieldModalState(null)}
        onSubmit={handleFieldModalSubmit}
      />

      <FieldTrashDialog
        field={trashFieldRequest}
        pending={changeField.remove.isPending}
        onClose={() => setTrashFieldRequest(null)}
        onConfirm={confirmTrashField}
      />

      {activeTableId ? (
        <ImportExportModal
          open={transferModal !== null}
          mode={transferModal ?? 'import'}
          tableId={activeTableId}
          fields={orderedFields}
          viewId={activeViewId}
          visibleFieldIds={columns.map((c) => c.id)}
          filter={viewFilter}
          sorts={recordSorts}
          search={searchTerm}
          onClose={() => setTransferModal(null)}
          onImported={(summary) => {
            notify(summary)
            void queryClient.invalidateQueries({ queryKey: keys.table(activeTableId) })
            void queryClient.invalidateQueries({ queryKey: keys.records(activeTableId) })
            void queryClient.invalidateQueries({ queryKey: keys.groups(activeTableId) })
            void queryClient.invalidateQueries({ queryKey: keys.summaries(activeTableId) })
          }}
          onExported={() => notify(t.exportStarted)}
        />
      ) : null}
    </AppShell>
  )
}
