import type { NetworkSettings } from '../components/NetworkView'
import type { GalleryFit } from '../components/RecordCollectionViews'
import type { TreeSettings } from '../components/TreeView'
import type { ColumnSummary, Field, Filter, GridColorRule, Sort } from './api/generated'
import type { CalendarSettings } from './calendar'
import type { ChartSettings } from './chart'
import { canColourBy, canStackKanban, isCalendarField, summaryOperatorsFor } from './fieldTypes'
import { type FormSettings, pruneFormSettings } from './formConditions'

/**
 * What a view saves in its `config`. The API calls it `unknown`; every part
 * has one owner: the grid layout is read here, the other kinds' settings are
 * owned by their views. Reading and writing both go through
 * `parseViewConfig` and `normalizeViewConfig`, so the rules for which saved
 * entries still count live only here.
 */
export const ROW_HEIGHTS = { short: 28, medium: 36, tall: 64, extraTall: 96 } as const
export type RowHeight = keyof typeof ROW_HEIGHTS

export interface ViewConfig {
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
  chart?: ChartSettings
  tree?: TreeSettings
  network?: NetworkSettings
  filter?: Filter
  search?: string
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

const strings = (value: unknown): string[] | undefined =>
  Array.isArray(value)
    ? value.filter((item): item is string => typeof item === 'string')
    : undefined

function entries<T>(
  value: unknown,
  keep: (item: Record<string, unknown>) => boolean,
): T[] | undefined {
  return Array.isArray(value)
    ? (value.filter((item) => isRecord(item) && keep(item)) as T[])
    : undefined
}

const hasString = (key: string) => (item: Record<string, unknown>) => typeof item[key] === 'string'

/** The part of the config that is an object with the given string, or nothing. */
function slice<T>(value: unknown, key?: string): T | undefined {
  return isRecord(value) && (key === undefined || typeof value[key] === 'string')
    ? (value as T)
    : undefined
}

/**
 * Reads what a view saved. A part of the wrong shape is left out, as if it
 * had never been saved; the other parts, known or not, stay as they are.
 */
export function parseViewConfig(raw: unknown): ViewConfig {
  if (!isRecord(raw)) return {}
  const { columns, rowHeight, colorByFieldId, search } = raw
  const known: ViewConfig = {
    columns: isRecord(columns)
      ? {
          ...columns,
          order: strings(columns.order),
          hidden: strings(columns.hidden),
          sizes: slice<Record<string, number>>(columns.sizes),
          frozen: typeof columns.frozen === 'number' ? columns.frozen : undefined,
        }
      : undefined,
    rowHeight:
      typeof rowHeight === 'string' && rowHeight in ROW_HEIGHTS
        ? (rowHeight as RowHeight)
        : undefined,
    sorts: entries<Sort>(raw.sorts, hasString('fieldId')),
    groups: entries<Sort>(raw.groups, hasString('fieldId')),
    summaries: entries<ColumnSummary>(
      raw.summaries,
      (item) => typeof item.fieldId === 'string' && typeof item.operator === 'string',
    ),
    colorByFieldId: typeof colorByFieldId === 'string' ? colorByFieldId : undefined,
    colorRules: entries<GridColorRule>(raw.colorRules, isRecord),
    kanban: slice(raw.kanban, 'stackFieldId'),
    calendar: slice(raw.calendar, 'startFieldId'),
    gallery: slice(raw.gallery),
    // The kinds below keep their own settings; each view reads its slice with its own defaults.
    form: slice(raw.form),
    chart: slice(raw.chart),
    tree: slice(raw.tree),
    network: slice(raw.network),
    filter: slice(raw.filter, 'operator'),
    search: typeof search === 'string' ? search : undefined,
  }
  return { ...raw, ...known }
}

export function pruneFilter(
  filter: Filter | undefined,
  fields: readonly Field[],
): Filter | undefined {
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

/**
 * Drops what the table no longer supports: filters, sorts, groups, summaries,
 * colours and the kanban, calendar, gallery and form settings that name a
 * field that is gone or no longer fits. Chart, tree and network settings name
 * fields their own views check, so they pass through.
 */
export function normalizeViewConfig(config: ViewConfig, fields: readonly Field[]): ViewConfig {
  const has = (id: string | undefined, fits: (field: Field) => boolean = () => true) =>
    fields.some((field) => field.id === id && fits(field))
  const attachment = (id?: string) =>
    has(id, (field) => field.type === 'attachment') ? id : undefined
  const sortable = (sort: Sort) => has(sort.fieldId, (field) => field.sortable)
  const { kanban, calendar, gallery, form } = config
  return {
    ...config,
    sorts: config.sorts?.filter(sortable),
    groups: config.groups?.filter(sortable),
    filter: pruneFilter(config.filter, fields),
    summaries: config.summaries?.filter((item) =>
      has(item.fieldId, (field) => summaryOperatorsFor(field).includes(item.operator)),
    ),
    colorByFieldId: has(config.colorByFieldId, canColourBy) ? config.colorByFieldId : undefined,
    colorRules: config.colorRules?.flatMap((rule) => {
      if (rule.fieldId && !has(rule.fieldId)) return []
      const filter = pruneFilter(rule.filter ?? undefined, fields)
      return filter ? [{ ...rule, filter }] : []
    }),
    kanban:
      kanban && has(kanban.stackFieldId, canStackKanban)
        ? { ...kanban, coverFieldId: attachment(kanban.coverFieldId) }
        : undefined,
    gallery: gallery ? { ...gallery, coverFieldId: attachment(gallery.coverFieldId) } : undefined,
    calendar:
      calendar && has(calendar.startFieldId, isCalendarField)
        ? {
            ...calendar,
            endFieldId: has(calendar.endFieldId, isCalendarField) ? calendar.endFieldId : undefined,
          }
        : undefined,
    form: form ? pruneFormSettings(form, fields) : undefined,
  }
}

/** What a saved config means for the table as it is now. */
export function viewConfigFor(raw: unknown, fields: readonly Field[]): ViewConfig {
  return normalizeViewConfig(parseViewConfig(raw), fields)
}
