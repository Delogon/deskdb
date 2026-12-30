import {
  formatClipboardCell,
  type GridColumn,
  type GridGroupHeader,
  type GridGroupLabels,
  type GridRow,
  type GridUser,
} from '@deskdb/grid'
import { ChevronRight, Plus } from 'lucide-react'
import { type ReactNode, useMemo } from 'react'
import { useI18n } from '../lib/i18n'
import type { ScrollPosition } from '../lib/viewLocation'
import { AttachmentCoverPicker } from './AttachmentField'
import { FieldValue, isEmptyValue } from './FieldValue'
import { ViewScroller } from './ViewScroller'

export type GalleryFit = 'cover' | 'contain'
const control =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

interface CollectionProps {
  name: string
  primary?: GridColumn
  fields: readonly GridColumn[]
  rows: readonly GridRow[]
  users?: readonly GridUser[]
  onOpen: (id: string) => void
  /** Adds a record; without it the view adds nothing. */
  onAdd?: () => void
  initialScroll?: ScrollPosition
  onScroll: (position: ScrollPosition) => void
  hasMore?: boolean
  loadingMore: boolean
  onLoadMore: () => void
  /** Only the records, for a place that has its own bar: a block of a page. */
  bare?: boolean
}

interface GalleryViewProps extends CollectionProps {
  fit: GalleryFit
  locked: boolean
  onFitChange?: (fit: GalleryFit) => void
  renderCover?: (row: GridRow, fit: GalleryFit) => ReactNode
  attachmentFields: readonly GridColumn[]
  coverFieldId?: string
  onCoverChange?: (id?: string) => void
}

interface ListViewProps extends CollectionProps {
  headers: readonly GridGroupHeader[]
  labels: GridGroupLabels
  onToggleGroup: (id: string) => void
  onAddToGroup: (id: string) => void
}

interface RecordFieldsProps {
  primary?: GridColumn
  fields: readonly GridColumn[]
  row: GridRow
  users?: readonly GridUser[]
}

function RecordFields({
  primary,
  fields,
  row,
  users,
  inline = false,
  wrapText,
}: RecordFieldsProps & { inline?: boolean; wrapText?: boolean }) {
  const shown = fields.filter(
    (field) => field.id !== primary?.id && !isEmptyValue(row.values[field.id]),
  )
  if (!shown.length) return null
  return (
    <dl className={inline ? 'mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5' : 'space-y-1.5'}>
      {shown.map((field) => (
        <div
          key={field.id}
          className={
            inline
              ? 'flex max-w-full items-center gap-1.5 text-xs'
              : 'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] items-center gap-1.5 text-xs'
          }
        >
          <dt className="shrink-0 truncate text-[var(--db-text-muted)]" title={field.name}>
            {field.name}
          </dt>
          <dd className="min-w-0">
            {wrapText && field.type === 'longText' ? (
              <span className="line-clamp-3 break-words">
                <FieldValue column={field} row={row} users={users} wrapText />
              </span>
            ) : (
              <FieldValue column={field} row={row} users={users} />
            )}
          </dd>
        </div>
      ))}
    </dl>
  )
}

function titleOf(
  row: GridRow,
  primary: GridColumn | undefined,
  users: readonly GridUser[] | undefined,
  fallback: string,
) {
  return (primary && formatClipboardCell(row.values[primary.id], primary, users).trim()) || fallback
}

function CollectionActions({
  onAdd,
  hasMore,
  loadingMore,
  onLoadMore,
  children,
}: Pick<CollectionProps, 'onAdd' | 'hasMore' | 'loadingMore' | 'onLoadMore'> & {
  children?: ReactNode
}) {
  const { t } = useI18n()
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2">
      {onAdd ? (
        <button type="button" className={control} onClick={onAdd}>
          <Plus size={14} aria-hidden="true" />
          {t.viewQuickAdd}
        </button>
      ) : (
        <span />
      )}
      <div className="flex flex-wrap items-center gap-2">
        {children}
        {hasMore ? (
          <button type="button" className={control} disabled={loadingMore} onClick={onLoadMore}>
            {loadingMore ? t.loading : t.viewLoadMore}
          </button>
        ) : null}
      </div>
    </div>
  )
}

export function GalleryView(props: GalleryViewProps) {
  const { t } = useI18n()
  const { rows, fields, primary, users, onOpen, fit, locked, onFitChange, renderCover } = props
  return (
    <div className="flex h-full flex-col bg-[var(--db-surface-subtle)]">
      {props.bare ? null : (
        <CollectionActions {...props}>
          <AttachmentCoverPicker
            fields={props.attachmentFields}
            fieldId={props.coverFieldId}
            locked={locked}
            onChange={(id) => props.onCoverChange?.(id)}
          />
          <label className="flex items-center gap-1.5 text-xs">
            {t.galleryImageFit}
            <select
              value={fit}
              className={control}
              disabled={locked}
              onChange={(event) => onFitChange?.(event.target.value as GalleryFit)}
            >
              <option value="cover">{t.galleryImageFill}</option>
              <option value="contain">{t.galleryImageContain}</option>
            </select>
          </label>
        </CollectionActions>
      )}
      <ViewScroller {...props}>
        {rows.length ? (
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,16rem),1fr))] gap-3 p-3">
            {rows.map((row) => {
              const title = titleOf(row, primary, users, t.viewUntitled)
              return (
                <li key={row.id}>
                  <article
                    className="relative flex h-full w-full flex-col overflow-hidden rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] text-left shadow-xs hover:border-[var(--db-accent)] focus-within:ring-2 focus-within:ring-[var(--db-accent)]"
                    style={
                      row.rowColor ? { borderInlineStart: `3px solid ${row.rowColor}` } : undefined
                    }
                  >
                    {renderCover?.(row, fit)}
                    <div className="w-full space-y-2 p-3.5">
                      <div className="flex items-center justify-between gap-2">
                        <button
                          type="button"
                          onClick={() => onOpen(row.id)}
                          className="min-w-0 truncate text-left font-semibold after:absolute after:inset-0 focus-visible:outline-none"
                          title={title}
                        >
                          {title}
                        </button>
                        <ChevronRight
                          className="shrink-0 text-[var(--db-text-muted)]"
                          size={15}
                          aria-hidden="true"
                        />
                      </div>
                      <RecordFields
                        primary={primary}
                        fields={fields}
                        row={row}
                        users={users}
                        wrapText={props.bare}
                      />
                    </div>
                  </article>
                </li>
              )
            })}
          </ul>
        ) : (
          <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.viewNoMatchingRecords}</p>
        )}
      </ViewScroller>
    </div>
  )
}

export function ListView(props: ListViewProps) {
  const { t } = useI18n()
  const { rows, headers, labels, fields, primary, users, onOpen, onToggleGroup, onAddToGroup } =
    props
  const lines = useMemo(() => {
    const byPosition = new Map<number, GridGroupHeader[]>()
    for (const header of headers) {
      const bucket = byPosition.get(header.beforeRow) ?? []
      bucket.push(header)
      byPosition.set(header.beforeRow, bucket)
    }
    const before = (index: number) => (byPosition.get(index) ?? []).map((header) => ({ header }))
    return [...rows.flatMap((row, index) => [...before(index), { row }]), ...before(rows.length)]
  }, [headers, rows])
  return (
    <div className="flex h-full flex-col bg-[var(--db-surface)]">
      {props.bare ? null : <CollectionActions {...props} />}
      <ViewScroller {...props}>
        {lines.length ? (
          <ul className="divide-y divide-[var(--db-border-subtle)]">
            {lines.map((item) => {
              if ('header' in item) {
                const { header } = item
                return (
                  <li
                    key={header.id}
                    className="flex items-center gap-2 bg-[var(--db-surface-subtle)] pr-3"
                    style={{ paddingInlineStart: 10 + header.level * 14 }}
                  >
                    <button
                      type="button"
                      aria-expanded={!header.collapsed}
                      aria-label={labels.toggle(header.field, header.value, header.collapsed)}
                      onClick={() => onToggleGroup(header.id)}
                      className="flex min-h-9 min-w-0 flex-1 items-center gap-2 rounded px-2 text-left text-xs font-semibold hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                    >
                      <ChevronRight
                        size={14}
                        aria-hidden="true"
                        className={header.collapsed ? 'shrink-0' : 'shrink-0 rotate-90'}
                      />
                      {header.color ? (
                        <span
                          className="size-2 shrink-0 rounded-full"
                          style={{ backgroundColor: header.color }}
                        />
                      ) : null}
                      <span className="truncate">{header.value}</span>
                      <span className="shrink-0 font-normal text-[var(--db-text-muted)]">
                        {labels.count(header.count, header.loadedCount)}
                      </span>
                    </button>
                    {header.canAdd ? (
                      <button
                        type="button"
                        aria-label={labels.add(header.field, header.value)}
                        className={control}
                        onClick={() => onAddToGroup(header.id)}
                      >
                        <Plus size={14} aria-hidden="true" />
                      </button>
                    ) : null}
                  </li>
                )
              }
              const { row } = item
              const title = titleOf(row, primary, users, t.viewUntitled)
              return (
                <li
                  key={row.id}
                  style={
                    row.rowColor ? { borderInlineStart: `3px solid ${row.rowColor}` } : undefined
                  }
                >
                  <article className="relative flex min-h-12 w-full items-center justify-between gap-2 px-4 py-2 text-left hover:bg-[var(--db-surface-hover)] focus-within:outline-2 focus-within:outline-offset-[-2px] focus-within:outline-[var(--db-accent)]">
                    <div className="min-w-0">
                      <button
                        type="button"
                        onClick={() => onOpen(row.id)}
                        className="block max-w-full truncate text-left text-sm font-semibold after:absolute after:inset-0 focus-visible:outline-none"
                        title={title}
                      >
                        {title}
                      </button>
                      <RecordFields
                        primary={primary}
                        fields={fields}
                        row={row}
                        users={users}
                        inline
                      />
                    </div>
                    <ChevronRight
                      size={16}
                      aria-hidden="true"
                      className="shrink-0 text-[var(--db-text-muted)]"
                    />
                  </article>
                </li>
              )
            })}
          </ul>
        ) : (
          <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.viewNoMatchingRecords}</p>
        )}
      </ViewScroller>
    </div>
  )
}
