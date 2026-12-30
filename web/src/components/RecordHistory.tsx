import { formatClipboardCell, type GridColumn, type GridUser } from '@deskdb/grid'
import { useState } from 'react'
import type {
  RecordHistoryChange,
  RecordHistoryEntry,
  RecordHistoryValue,
} from '../lib/api/generated'
import { useRecordHistory, useTable } from '../lib/api/queries'
import { fill, type Messages, plural, useI18n } from '../lib/i18n'
import { ChangeDialog } from './ChangeView'

/** Entries by the same person this close together read as one group. */
export const HISTORY_GROUP_WINDOW_MS = 10 * 60 * 1000

export interface HistoryGroup {
  key: string
  actorId?: string
  actorName?: string
  /** When the newest entry of the group happened. */
  at: string
  entries: RecordHistoryEntry[]
}

/**
 * Groups history entries, newest first, by who made them and when: an entry
 * joins the group above it when the same person made it within the window
 * of the group's newest entry.
 */
export function groupHistory(
  entries: readonly RecordHistoryEntry[],
  windowMs = HISTORY_GROUP_WINDOW_MS,
): HistoryGroup[] {
  const groups: HistoryGroup[] = []
  for (const entry of entries) {
    const last = groups.at(-1)
    if (
      last &&
      last.actorId === entry.actor?.id &&
      Date.parse(last.at) - Date.parse(entry.at) <= windowMs
    ) {
      last.entries.push(entry)
      continue
    }
    groups.push({
      key: entry.id,
      actorId: entry.actor?.id,
      actorName: entry.actor?.name,
      at: entry.at,
      entries: [entry],
    })
  }
  return groups
}

function summary(entry: RecordHistoryEntry, t: Messages): string {
  const changes = entry.changes ?? []
  switch (entry.action) {
    case 'create':
      return t.historyCreate
    case 'delete':
      return t.historyDelete
    case 'restore':
      return t.historyRestore
    case 'link':
      return t.historyLink
    case 'unlink':
      return t.historyUnlink
    case 'comment':
      return t.historyComment
    default:
      return changes.length === 1
        ? fill(t.historyUpdateOne, { field: changes[0]?.fieldName ?? '' })
        : fill(t.historyUpdate, { count: changes.length })
  }
}

function sourceLabel(source: RecordHistoryEntry['source'], t: Messages): string | null {
  switch (source) {
    case 'api':
      return t.historySourceApi
    case 'import':
      return t.historySourceImport
    case 'automation':
      return t.historySourceAutomation
    case 'page':
      return t.historySourcePage
    case 'form':
      return t.historySourceForm
    default:
      return null
  }
}

/**
 * Shows one value of a change. A list of things (linked records, files,
 * options, members) shows as chips; anything else reads as the grid shows
 * it, with the type the field had when the value was written.
 */
function HistoryValue({
  value,
  change,
  field,
  users,
  removed,
}: {
  value: RecordHistoryValue
  change: RecordHistoryChange
  field?: GridColumn
  users?: readonly GridUser[]
  removed?: boolean
}) {
  const { t } = useI18n()
  const tone = removed
    ? 'text-[var(--db-text-muted)] line-through decoration-[var(--db-danger)]'
    : 'text-[var(--db-text)]'
  if (value.value == null) {
    return <span className="text-xs italic text-[var(--db-text-muted)]">{t.historyEmptyValue}</span>
  }
  if (value.items?.length) {
    return (
      <span className="inline-flex flex-wrap gap-1">
        {value.items.map((item) => (
          <span
            key={item.id}
            className={`inline-flex items-center gap-1 rounded bg-[var(--db-surface-subtle)] px-1.5 py-0.5 text-xs ${tone}`}
          >
            {item.color ? (
              <span
                aria-hidden="true"
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: item.color }}
              />
            ) : null}
            {item.label || (change.fieldType === 'link' ? t.historyUnnamed : item.id)}
          </span>
        ))}
      </span>
    )
  }
  // A field's options (a number's format, say) only apply to values written
  // while it had the type it has now.
  const column: GridColumn = {
    id: change.fieldId,
    name: change.fieldName,
    type: change.fieldType,
    options: field?.type === change.fieldType ? field.options : undefined,
  }
  const text = formatClipboardCell(value.value, column, users)
  return <span className={`whitespace-pre-wrap break-words text-xs ${tone}`}>{text}</span>
}

export function HistoryChange({
  change,
  field,
  users,
}: {
  change: RecordHistoryChange
  field?: GridColumn
  users?: readonly GridUser[]
}) {
  const { t } = useI18n()
  const hadValue = change.old.value != null
  return (
    <li className="space-y-0.5">
      <p className="text-xs font-medium text-[var(--db-text-muted)]">{change.fieldName}</p>
      <p className="flex flex-wrap items-center gap-1.5">
        {hadValue ? (
          <>
            <span className="sr-only">{t.historyBefore}</span>
            <HistoryValue value={change.old} change={change} field={field} users={users} removed />
            <span aria-hidden="true" className="text-xs text-[var(--db-text-muted)]">
              →
            </span>
            <span className="sr-only">{t.historyAfter}</span>
          </>
        ) : null}
        <HistoryValue value={change.new} change={change} field={field} users={users} />
      </p>
    </li>
  )
}

interface RecordHistoryProps {
  tableId: string
  recordId: string
  /** The table's fields now, for how their values are formatted. */
  fields: readonly GridColumn[]
  users?: readonly GridUser[]
}

/** The timeline of who changed what on a record, kept live by realtime. */
export function RecordHistory({ tableId, recordId, fields, users }: RecordHistoryProps) {
  const { t, locale } = useI18n()
  const history = useRecordHistory(tableId, recordId)
  // A time series keeps no history of its records unless asked to.
  const storage = useTable(tableId).data?.storage
  const historyOff = storage?.kind === 'time_series' && !storage.historyPerRecord
  const [openChange, setOpenChange] = useState<string | null>(null)
  const entries = history.data?.pages.flatMap((page) => page.entries ?? []) ?? []
  const groups = groupHistory(entries)
  const byId = new Map(fields.map((field) => [field.id, field]))
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

  return (
    <section
      aria-labelledby={`history-${recordId}`}
      className="space-y-3 border-t border-[var(--db-border)] pt-4"
    >
      <h3 id={`history-${recordId}`} className="text-sm font-semibold">
        {t.historyTitle}
      </h3>
      {history.isError ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {t.historyFailed}
        </p>
      ) : history.isPending ? (
        <p role="status" className="text-xs text-[var(--db-text-muted)]">
          {t.loading}
        </p>
      ) : groups.length === 0 ? (
        <p className="text-xs text-[var(--db-text-muted)]">
          {historyOff ? t.historyOffForTable : t.historyEmpty}
        </p>
      ) : (
        <ol className="space-y-4">
          {groups.map((group) => (
            <li key={group.key} className="space-y-2">
              <p className="flex flex-wrap items-baseline gap-x-2 text-xs">
                <span className="font-semibold">{group.actorName ?? t.historySomeone}</span>
                <time dateTime={group.at} className="text-[var(--db-text-muted)]">
                  {when.format(new Date(group.at))}
                </time>
              </p>
              <ol className="space-y-2 border-l-2 border-[var(--db-border)] pl-3">
                {group.entries.map((entry) => {
                  const source = sourceLabel(entry.source, t)
                  return (
                    <li key={entry.id} className="space-y-1.5">
                      <p className="text-xs text-[var(--db-text-muted)]">
                        {summary(entry, t)}
                        {source ? ` · ${source}` : ''}
                      </p>
                      {entry.changeId && (entry.changeRecords ?? 0) > 1 ? (
                        <p className="text-xs">
                          <button
                            type="button"
                            className="text-[var(--db-accent)] underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                            aria-label={`${t.historyOpenChange}: ${plural(
                              locale,
                              entry.changeRecords ?? 0,
                              {
                                one: t.historyPartOfChangeOne,
                                other: fill(t.historyPartOfChange, {
                                  count: entry.changeRecords ?? 0,
                                }),
                              },
                            )}`}
                            onClick={() => setOpenChange(entry.changeId ?? null)}
                          >
                            {fill(t.historyPartOfChange, { count: entry.changeRecords ?? 0 })}
                          </button>
                        </p>
                      ) : null}
                      {entry.changes?.length ? (
                        <ul className="space-y-1.5">
                          {entry.changes.map((change) => (
                            <HistoryChange
                              key={change.fieldId}
                              change={change}
                              field={byId.get(change.fieldId)}
                              users={users}
                            />
                          ))}
                        </ul>
                      ) : null}
                    </li>
                  )
                })}
              </ol>
            </li>
          ))}
        </ol>
      )}
      <ChangeDialog changeId={openChange} onClose={() => setOpenChange(null)} />
      {history.hasNextPage ? (
        <button
          type="button"
          className="rounded-md border border-[var(--db-border)] px-2.5 py-1.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40"
          disabled={history.isFetchingNextPage}
          onClick={() => void history.fetchNextPage()}
        >
          {t.historyLoadOlder}
        </button>
      ) : null}
    </section>
  )
}
