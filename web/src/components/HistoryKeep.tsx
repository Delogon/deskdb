import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useHistoryKeep, useSetHistoryKeep } from '../lib/api/largeTable'
import { fill, useI18n } from '../lib/i18n'

const smallButton =
  'inline-flex min-h-7 items-center rounded-md border border-[var(--db-border)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

/**
 * How long one table keeps its change history. Undo and the record history of
 * the table end where its history ends, and the text says so.
 */
export function HistoryKeep({
  baseId,
  tableId,
  canChange,
}: {
  baseId: string
  tableId: string
  canChange: boolean
}) {
  const { t, locale } = useI18n()
  const id = useId()
  const keep = useHistoryKeep(baseId, tableId)
  const set = useSetHistoryKeep(baseId, tableId)
  const [editing, setEditing] = useState(false)
  const [days, setDays] = useState('')
  if (!keep.data) return null
  const k = keep.data
  const summary =
    k.days !== null
      ? fill(t.historyKeepDays, { days: k.days })
      : k.instanceDays > 0
        ? fill(t.historyKeepInstance, { days: k.instanceDays })
        : t.historyKeepForever

  const save = (event: FormEvent, value: number | null) => {
    event.preventDefault()
    set.mutate(value, { onSuccess: () => setEditing(false) })
  }

  return (
    <div className="mt-1 text-xs text-[var(--db-text-muted)]">
      <span>
        {t.historyKeepLabel}: {summary}
      </span>
      {canChange && !editing ? (
        <button
          type="button"
          className={`${smallButton} ml-2`}
          onClick={() => {
            setDays(k.days === null ? '' : String(k.days))
            setEditing(true)
          }}
        >
          {t.historyKeepEdit}
        </button>
      ) : null}
      {editing ? (
        <form
          className="mt-1 flex flex-wrap items-center gap-2"
          onSubmit={(e) => save(e, Number(days))}
        >
          <label htmlFor={id}>{t.historyKeepDaysLabel}</label>
          <input
            id={id}
            type="number"
            min={1}
            max={36500}
            required
            value={days}
            onChange={(e) => setDays(e.target.value)}
            className="w-24 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs text-[var(--db-text)]"
          />
          <button type="submit" className={smallButton} disabled={set.isPending}>
            {t.save}
          </button>
          <button
            type="button"
            className={smallButton}
            disabled={set.isPending}
            onClick={(e) => save(e, null)}
          >
            {t.historyKeepFollow}
          </button>
          <button type="button" className={smallButton} onClick={() => setEditing(false)}>
            {t.cancel}
          </button>
        </form>
      ) : null}
      {k.oldest ? (
        <span className="block">
          {fill(t.historyKeepOldest, { date: new Date(k.oldest).toLocaleDateString(locale) })}
        </span>
      ) : null}
      <span className="block">{t.historyKeepNote}</span>
      {set.error ? (
        <span role="alert" className="block text-[var(--db-danger)]">
          {describeError(set.error)}
        </span>
      ) : null}
    </div>
  )
}
