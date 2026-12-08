import { lazy, type ReactNode, Suspense } from 'react'
import { KanbanView } from '../../components/KanbanView'
import { GalleryView, ListView } from '../../components/RecordCollectionViews'
import type { View } from '../../lib/api/queries'
import { dateValue, dayStart } from '../../lib/calendar'
import { useI18n } from '../../lib/i18n'
import { GridBody } from './GridBody'
import type { ViewContext } from './viewContext'

// The calendar, form, chart, tree and network views load as their own chunks.
const CalendarView = lazy(() =>
  import('../../components/CalendarView').then((m) => ({ default: m.CalendarView })),
)
const FormView = lazy(() =>
  import('../../components/FormView').then((m) => ({ default: m.FormView })),
)
const ChartView = lazy(() => import('../../components/ChartView'))
const TreeView = lazy(() => import('../../components/TreeView'))
const NetworkView = lazy(() => import('../../components/NetworkView'))

function Loading({ children }: { children: ReactNode }) {
  const { t } = useI18n()
  return <Suspense fallback={<p className="p-6 text-sm">{t.loading}</p>}>{children}</Suspense>
}

/** What a kind of view is, and how the page shows it. */
interface ViewKind {
  /** The view lists the table's records, so the toolbar can organise, add and export them. */
  loadsRecords: boolean
  /** Records can be grouped by fields. */
  grouping: boolean
  /** The toolbar offers the grid's layout and accessibility controls. */
  gridToolbar: boolean
  render: (ctx: ViewContext) => ReactNode
}

const kanban: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => {
    const { field, coverField, counts } = ctx.kanban
    return (
      <KanbanView
        key={`kanban-${ctx.scroll.key}`}
        name={ctx.view.name}
        fields={ctx.columns}
        displayFields={ctx.visibleColumns}
        groupBy={field}
        rows={ctx.rows}
        users={ctx.users}
        counts={counts}
        locked={ctx.view.locked}
        onGroupByChange={(stackFieldId) =>
          ctx.save((config) => ({ ...config, kanban: { ...config.kanban, stackFieldId } }))
        }
        onMove={(rowId, value) => {
          if (field && ctx.canWrite) ctx.commitCells([{ rowId, columnId: field.id, value }])
        }}
        coverFieldId={coverField?.id}
        onCoverChange={(id) => {
          if (field)
            ctx.save((config) => ({
              ...config,
              kanban: { stackFieldId: field.id, ...config.kanban, coverFieldId: id },
            }))
        }}
        renderCover={(row) => ctx.renderCover(row, coverField)}
        onAdd={(value) => {
          if (field) ctx.addAndOpen({ [field.id]: value })
        }}
        onOpen={ctx.openRecord}
        initialScroll={ctx.scroll.initial}
        onScroll={ctx.scroll.onChange}
        hasMore={ctx.paging.hasMore}
        loadingMore={ctx.paging.loadingMore}
        onLoadMore={ctx.paging.loadMore}
      />
    )
  },
}

const calendar: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => {
    const { start, end } = ctx.calendar
    return (
      <Loading>
        <CalendarView
          key={`calendar-${ctx.scroll.key}`}
          name={ctx.view.name}
          rows={ctx.rows}
          primary={ctx.columns.find((column) => column.isPrimary)}
          availableFields={ctx.calendar.fields}
          startField={start}
          endField={end}
          layout={ctx.calendar.layout}
          focus={ctx.calendar.focus}
          days={ctx.calendar.days}
          jump={ctx.calendar.jump}
          locked={ctx.view.locked}
          onSettingsChange={(calendar) => ctx.save((config) => ({ ...config, calendar }))}
          onFocusChange={ctx.calendar.setFocus}
          onAdd={
            ctx.canWrite
              ? (date) => {
                  if (start) ctx.addAndOpen({ [start.id]: dateValue(dayStart(date), start.type) })
                }
              : undefined
          }
          onOpen={ctx.openRecord}
          onMove={ctx.calendar.moveRecord}
          initialScroll={ctx.scroll.initial}
          onScroll={ctx.scroll.onChange}
          hasMore={ctx.paging.hasMore}
          loadingMore={ctx.paging.loadingMore}
          onLoadMore={ctx.paging.loadMore}
        />
      </Loading>
    )
  },
}

/** What the gallery and the list share. */
function collectionProps(ctx: ViewContext) {
  return {
    name: ctx.view.name,
    primary: ctx.columns.find((column) => column.isPrimary),
    fields: ctx.visibleColumns,
    users: ctx.users,
    onOpen: ctx.openRecord,
    onAdd: ctx.canWrite ? () => ctx.addAndOpen({}) : undefined,
    initialScroll: ctx.scroll.initial,
    onScroll: ctx.scroll.onChange,
    hasMore: ctx.paging.hasMore,
    loadingMore: ctx.paging.loadingMore,
    onLoadMore: ctx.paging.loadMore,
  }
}

const gallery: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => (
    <GalleryView
      key={`gallery-${ctx.scroll.key}`}
      {...collectionProps(ctx)}
      rows={ctx.rows}
      fit={ctx.config.gallery?.fit ?? 'cover'}
      locked={ctx.view.locked}
      attachmentFields={ctx.attachmentColumns}
      coverFieldId={ctx.galleryCoverField?.id}
      onFitChange={(fit) =>
        ctx.save((config) => ({ ...config, gallery: { ...config.gallery, fit } }))
      }
      onCoverChange={(id) =>
        ctx.save((config) => ({
          ...config,
          gallery: { fit: 'cover', ...config.gallery, coverFieldId: id },
        }))
      }
      renderCover={(row, fit) => ctx.renderCover(row, ctx.galleryCoverField, fit)}
    />
  ),
}

const list: ViewKind = {
  loadsRecords: true,
  grouping: true,
  gridToolbar: false,
  render: (ctx) => (
    <ListView
      key={`list-${ctx.scroll.key}`}
      {...collectionProps(ctx)}
      rows={ctx.grouping.rows}
      headers={ctx.grouping.headers}
      labels={ctx.grouping.labels}
      onToggleGroup={ctx.grouping.toggle}
      onAddToGroup={ctx.grouping.addTo}
    />
  ),
}

const chart: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => (
    <Loading>
      <ChartView
        key={`chart-${ctx.view.id}`}
        name={ctx.view.name}
        tableId={ctx.tableId}
        viewId={ctx.view.id}
        fields={ctx.visibleColumns}
        config={ctx.config.chart}
        locked={ctx.view.locked}
        onConfigChange={(chart) => ctx.save((config) => ({ ...config, chart }))}
        onOpen={ctx.openRecord}
        filter={ctx.filter}
        search={ctx.search || undefined}
        workspaceTimeZone={ctx.workspaceTimeZone}
      />
    </Loading>
  ),
}

const tree: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => (
    <Loading>
      <TreeView
        key={`tree-${ctx.view.id}`}
        name={ctx.view.name}
        tableId={ctx.tableId}
        viewId={ctx.view.id}
        fields={ctx.visibleColumns}
        config={ctx.config.tree}
        locked={ctx.view.locked}
        onConfigChange={(tree) => ctx.save((config) => ({ ...config, tree }))}
        onOpen={ctx.openRecord}
        baseId={ctx.baseId}
        filter={ctx.filter}
        sorts={ctx.sorts.length ? ctx.sorts : undefined}
        users={ctx.users}
        canWrite={ctx.canWrite}
      />
    </Loading>
  ),
}

const network: ViewKind = {
  loadsRecords: true,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => (
    <Loading>
      <NetworkView
        key={`network-${ctx.view.id}`}
        name={ctx.view.name}
        tableId={ctx.tableId}
        viewId={ctx.view.id}
        fields={ctx.visibleColumns}
        config={ctx.config.network}
        locked={ctx.view.locked}
        onConfigChange={(network) => ctx.save((config) => ({ ...config, network }))}
        onOpen={ctx.openRecord}
        baseId={ctx.baseId}
        filter={ctx.filter}
        search={ctx.search || undefined}
        onOpenIn={ctx.openRecordInTable}
      />
    </Loading>
  ),
}

const form: ViewKind = {
  loadsRecords: false,
  grouping: false,
  gridToolbar: false,
  render: (ctx) => (
    <Loading>
      <FormView
        key={`form-${ctx.view.id}`}
        name={ctx.view.name}
        fields={ctx.fieldColumns}
        settings={ctx.config.form}
        users={ctx.users}
        locked={ctx.view.locked}
        onConfigure={async (form) => {
          await ctx.save((config) => ({ ...config, form }), false)
        }}
        onCreate={ctx.createFormRecord}
        onUpload={(recordId, fieldId, file) =>
          ctx.uploadAttachments({ tableId: ctx.tableId, recordId, fieldId }, [file])
        }
      />
    </Loading>
  ),
}

const grid: ViewKind = {
  loadsRecords: true,
  grouping: true,
  gridToolbar: true,
  render: (ctx) => <GridBody ctx={ctx} />,
}

/** One entry for each kind of view; a new kind is a new entry here. */
export const viewRegistry: Record<View['kind'], ViewKind> = {
  grid,
  kanban,
  calendar,
  gallery,
  list,
  form,
  chart,
  tree,
  network,
}
