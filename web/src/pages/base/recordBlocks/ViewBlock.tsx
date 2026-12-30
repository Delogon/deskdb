// A shared view on a page, drawn by the same components as the view itself.
// The records come with the page's data; a chart, a tree and a network read
// their own, and a form creates records.
import { Grid, type GridRow } from '@deskdb/grid'
import { lazy, Suspense, useState } from 'react'
import { AttachmentCover } from '../../../components/AttachmentField'
import { KanbanView } from '../../../components/KanbanView'
import { GalleryView, ListView } from '../../../components/RecordCollectionViews'
import { describe as describeError } from '../../../lib/api/errors'
import type { Filter } from '../../../lib/api/generated'
import { calendarDays, weekStartsOn } from '../../../lib/calendar'
import { canStackKanban, isCalendarField } from '../../../lib/fieldTypes'
import { useGridLabels } from '../../../lib/gridLabels'
import { useI18n } from '../../../lib/i18n'
import { viewConfigFor } from '../../../lib/viewConfig'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from '../blocks/types'
import { useCellRegistry } from '../useCellRegistry'
import { BlockFrame, Empty, LoadMore } from './BlockFrame'
import { emptyText } from './emptyText'
import { wrapCards, wrapRows } from './narrow'
import { RecordPeek, useBlockWrites } from './RecordPeek'
import { pick, recordsResult, useBlockRecords, useBlockTable } from './records'

const CalendarView = lazy(() =>
  import('../../../components/CalendarView').then((m) => ({ default: m.CalendarView })),
)
const FormView = lazy(() =>
  import('../../../components/FormView').then((m) => ({ default: m.FormView })),
)
const ChartView = lazy(() => import('../../../components/ChartView'))
const TreeView = lazy(() => import('../../../components/TreeView'))
const NetworkView = lazy(() => import('../../../components/NetworkView'))

const none = () => {}
const noRows: readonly GridRow[] = []

export default function ViewBlock({
  block,
  props,
  result,
  variables,
  refresh,
}: BlockComponentProps<'view'>) {
  const { t, locale } = useI18n()
  const text = usePageText()
  const labels = useGridLabels()
  const data = recordsResult(result)
  const more = useBlockRecords(block.id, data, variables)
  const table = useBlockTable(props.tableId, more.records)
  const writes = useBlockWrites(props.tableId, refresh)
  const registry = useCellRegistry(props.tableId)
  const [open, setOpen] = useState<string>()
  const [focus, setFocus] = useState(() => new Date())

  const view = table.table?.views?.find(({ id }) => id === props.viewId)
  const config = viewConfigFor(view?.config, table.fields)
  const hidden = new Set(config.columns?.hidden ?? [])
  // A list of records has its columns in the answer; the other kinds show the
  // view's own.
  const ids =
    data.fieldIds ??
    [...(config.columns?.order ?? []), ...table.fields.map((field) => field.id)].filter(
      (id, index, all) => !hidden.has(id) && all.indexOf(id) === index,
    )
  const columns = pick(table.columns, ids).map((column) => ({ ...column, readOnly: true }))
  const primary = table.columns.find((column) => column.isPrimary)
  const rows = data.records ? table.rows : noRows
  const name = data.name ?? ''
  const collection = {
    bare: true,
    name,
    primary,
    fields: columns,
    users: table.users,
    onOpen: setOpen,
    onScroll: none,
    hasMore: more.hasMore,
    loadingMore: more.loadingMore,
    onLoadMore: more.loadMore,
  }
  const own = {
    name,
    tableId: props.tableId,
    viewId: props.viewId,
    fields: columns,
    locked: true,
    onConfigChange: none,
    onOpen: setOpen,
  }
  // The views that read their own data get the view's filter and the block's.
  // The server puts the values in: it knows the fields and the time zone.
  const both = (narrowed: Filter | undefined) =>
    config.filter && narrowed
      ? { operator: 'and', args: [config.filter, narrowed] }
      : (config.filter ?? narrowed)
  const filter = both(data.filter)

  const records = () => {
    const attachment = (id: string | undefined) =>
      table.columns.find((column) => column.id === id && column.type === 'attachment')
    const cover = (row: GridRow, id: string | undefined, fit?: 'cover' | 'contain') => {
      const field = attachment(id)
      return field ? (
        <AttachmentCover
          path={{ tableId: props.tableId, recordId: row.id, fieldId: field.id }}
          value={row.values[field.id]}
          fit={fit}
        />
      ) : null
    }
    if (rows.length === 0 && data.kind !== 'calendar') {
      return (
        <Empty>
          {emptyText(
            text,
            table.table?.name ?? '',
            // With the variables still in it, so that it can name their values.
            both(props.filter as Filter | undefined) as Parameters<typeof emptyText>[2],
            variables,
            table.columns,
            table.users,
          )}
        </Empty>
      )
    }
    if (data.kind === 'gallery') {
      return (
        <GalleryView
          {...collection}
          rows={rows}
          fit={config.gallery?.fit ?? 'cover'}
          locked
          attachmentFields={[]}
          renderCover={(row, fit) => cover(row, config.gallery?.coverFieldId, fit)}
        />
      )
    }
    if (data.kind === 'list') {
      return (
        <ListView
          {...collection}
          rows={rows}
          headers={[]}
          labels={labels.group}
          onToggleGroup={none}
          onAddToGroup={none}
        />
      )
    }
    const stacks = table.columns.filter(canStackKanban)
    const groupBy = stacks.find(({ id }) => id === config.kanban?.stackFieldId) ?? stacks[0]
    if (data.kind === 'kanban' && groupBy) {
      return (
        <KanbanView
          name={name}
          fields={primary ? [primary, ...columns] : columns}
          displayFields={columns}
          groupBy={{ ...groupBy, readOnly: true }}
          rows={rows}
          users={table.users}
          counts={new Map()}
          locked
          onMove={none}
          onOpen={setOpen}
          renderCover={(row) => cover(row, config.kanban?.coverFieldId)}
          onScroll={none}
          hasMore={more.hasMore}
          loadingMore={more.loadingMore}
          onLoadMore={more.loadMore}
        />
      )
    }
    const dates = table.columns.filter(isCalendarField)
    const start = dates.find(({ id }) => id === config.calendar?.startFieldId) ?? dates[0]
    if (data.kind === 'calendar' && start) {
      const layout = config.calendar?.layout ?? 'month'
      return (
        <CalendarView
          name={name}
          rows={rows}
          primary={primary}
          availableFields={dates}
          startField={{ ...start, readOnly: true }}
          endField={dates.find(({ id }) => id !== start.id && id === config.calendar?.endFieldId)}
          layout={layout}
          focus={focus}
          days={calendarDays(focus, layout, weekStartsOn(locale))}
          locked
          onSettingsChange={none}
          onFocusChange={setFocus}
          onOpen={setOpen}
          onMove={none}
          onScroll={none}
          hasMore={more.hasMore}
          loadingMore={more.loadingMore}
          onLoadMore={more.loadMore}
        />
      )
    }
    return (
      <Grid
        ariaLabel={name}
        tabLeaves
        columns={columns}
        rows={rows}
        users={table.users}
        labels={labels}
        cellRegistry={registry}
        onExpandRecord={setOpen}
        onLoadMore={more.loadMore}
        hasMore={more.hasMore}
        loadingMore={more.loadingMore}
      />
    )
  }

  const content = () => {
    if (data.kind === 'form') {
      return (
        <FormView
          name={name}
          fields={table.columns.filter((column) => ids.includes(column.id))}
          settings={config.form}
          users={table.users}
          locked
          onConfigure={async () => {}}
          onCreate={async (values) => {
            const [id] = (await writes.edits.insert([values], props.viewId)) ?? []
            refresh()
            return id ?? ''
          }}
          onUpload={(recordId, fieldId, file) =>
            writes.uploadAttachments({ tableId: props.tableId, recordId, fieldId }, [file])
          }
        />
      )
    }
    if (data.kind === 'chart') {
      return <ChartView {...own} config={config.chart} filter={filter} />
    }
    if (data.kind === 'tree') {
      return (
        <TreeView
          {...own}
          config={config.tree}
          baseId={table.table?.baseId ?? ''}
          filter={filter}
          users={table.users}
          canWrite={false}
        />
      )
    }
    if (data.kind === 'network') {
      return (
        <NetworkView
          {...own}
          config={config.network}
          baseId={table.table?.baseId ?? ''}
          filter={filter}
          onOpenIn={none}
        />
      )
    }
    return records()
  }

  return (
    <BlockFrame title={name} dropped={data.dropped} filterIncomplete={data.filterIncomplete} fill>
      {table.error ? (
        <Empty>{describeError(table.error)}</Empty>
      ) : !table.table ? (
        <Empty>{t.loading}</Empty>
      ) : (
        <div
          className={`min-h-0 flex-1 overflow-auto ${
            data.kind === 'gallery' ? wrapCards : data.kind === 'list' ? wrapRows : ''
          }`}
        >
          <Suspense fallback={<Empty>{t.loading}</Empty>}>{content()}</Suspense>
        </div>
      )}
      {data.records && rows.length ? <LoadMore {...more} /> : null}
      <RecordPeek
        tableId={props.tableId}
        recordId={open}
        ids={rows.map((row) => row.id)}
        onOpen={setOpen}
        onWritten={refresh}
      />
    </BlockFrame>
  )
}
