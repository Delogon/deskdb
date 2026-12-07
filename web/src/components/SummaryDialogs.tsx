import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useTable } from '../lib/api/queries'
import {
  type SummaryInput,
  useCreateSummary,
  useDeleteSummary,
  useRefreshSummary,
  useSummary,
} from '../lib/api/retention'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

// M7-D14: the dialog that defines a summary of a time series, and the one
// that shows how current a summary table is.

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

const buckets = ['minute', 'hour', 'day', 'week', 'month'] as const
const aggregates = ['min', 'max', 'avg', 'sum', 'count', 'first', 'last'] as const

export function NewSummaryDialog({
  baseId,
  tableId,
  name,
  open,
  onClose,
}: {
  baseId: string
  tableId: string
  name: string
  open: boolean
  onClose: () => void
}) {
  const { t } = useI18n()
  const id = useId()
  const table = useTable(open ? tableId : undefined)
  const create = useCreateSummary(baseId, tableId)
  const [title, setTitle] = useState('')
  const [bucket, setBucket] = useState<SummaryInput['bucket']>('hour')
  const [series, setSeries] = useState<string[]>([])
  const [picks, setPicks] = useState<Record<string, string[]>>({})
  const [error, setError] = useState<string>()

  const fields = table.data?.fields ?? []
  const seriesIds = new Set(table.data?.storage.seriesFieldIds ?? [])
  const seriesFields = fields.filter((f) => seriesIds.has(f.id))
  const numberFields = fields.filter((f) => f.type === 'number' && !seriesIds.has(f.id))
  const label = (b: (typeof buckets)[number]) =>
    ({
      minute: t.summaryBucketMinute,
      hour: t.summaryBucketHour,
      day: t.summaryBucketDay,
      week: t.summaryBucketWeek,
      month: t.summaryBucketMonth,
    })[b]
  const aggLabel = (a: (typeof aggregates)[number]) =>
    ({
      min: t.summaryAggMin,
      max: t.summaryAggMax,
      avg: t.summaryAggAvg,
      sum: t.summaryAggSum,
      count: t.summaryAggCount,
      first: t.summaryAggFirst,
      last: t.summaryAggLast,
    })[a]
  const toggle = (list: string[], value: string) =>
    list.includes(value) ? list.filter((x) => x !== value) : [...list, value]

  const save = async (event: FormEvent) => {
    event.preventDefault()
    setError(undefined)
    const values = Object.entries(picks)
      .filter(([, aggs]) => aggs.length > 0)
      .map(([fieldId, aggs]) => ({
        fieldId,
        aggregates: aggs as (typeof aggregates)[number][],
      }))
    try {
      await create.mutateAsync({
        name: title.trim() || undefined,
        bucket,
        seriesFieldIds: series,
        values,
      })
      onClose()
    } catch (err) {
      setError(describeError(err))
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      closeLabel={t.close}
      title={fill(t.summaryNewTitle, { name })}
    >
      <form onSubmit={save} className="space-y-4">
        <p className="text-sm">{t.summaryIntro}</p>
        <label htmlFor={`${id}-name`} className="block text-sm">
          {t.summaryName}
          <input
            id={`${id}-name`}
            className={control}
            value={title}
            maxLength={120}
            onChange={(event) => setTitle(event.target.value)}
          />
        </label>
        <label htmlFor={`${id}-bucket`} className="block text-sm">
          {t.summaryBucket}
          <select
            id={`${id}-bucket`}
            className={control}
            value={bucket}
            onChange={(event) => setBucket(event.target.value as SummaryInput['bucket'])}
          >
            {buckets.map((b) => (
              <option key={b} value={b}>
                {label(b)}
              </option>
            ))}
          </select>
        </label>
        {seriesFields.length > 0 ? (
          <fieldset className="space-y-1 text-sm">
            <legend className="font-medium">{t.summarySeries}</legend>
            {seriesFields.map((f) => (
              <label key={f.id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={series.includes(f.id)}
                  onChange={() => setSeries(toggle(series, f.id))}
                />
                {f.name}
              </label>
            ))}
          </fieldset>
        ) : null}
        <fieldset className="space-y-2 text-sm">
          <legend className="font-medium">{t.summaryValues}</legend>
          {numberFields.length === 0 ? (
            <p className="text-[var(--db-text-muted)]">{t.summaryNoNumbers}</p>
          ) : null}
          {numberFields.map((f) => (
            <div key={f.id}>
              <span className="block font-medium">{f.name}</span>
              <span className="flex flex-wrap gap-x-3 gap-y-1">
                {aggregates.map((a) => (
                  <label key={a} className="flex items-center gap-1.5">
                    <input
                      type="checkbox"
                      checked={(picks[f.id] ?? []).includes(a)}
                      onChange={() => setPicks({ ...picks, [f.id]: toggle(picks[f.id] ?? [], a) })}
                    />
                    {aggLabel(a)}
                  </label>
                ))}
              </span>
            </div>
          ))}
          <p className="text-xs text-[var(--db-text-muted)]">{t.summaryAvgNote}</p>
        </fieldset>
        {error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        <div className="flex justify-end gap-2">
          <button type="button" className={button} onClick={onClose}>
            {t.cancel}
          </button>
          <button
            type="submit"
            className={`${button} bg-[var(--db-accent-soft)] font-medium`}
            disabled={create.isPending}
          >
            {t.summaryCreate}
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function SummaryStatusDialog({
  baseId,
  tableId,
  name,
  open,
  onClose,
}: {
  baseId: string
  tableId: string
  name: string
  open: boolean
  onClose: () => void
}) {
  const { t, locale } = useI18n()
  const summary = useSummary(baseId, tableId, open)
  const refresh = useRefreshSummary(baseId, tableId)
  const remove = useDeleteSummary(baseId, tableId)
  const [error, setError] = useState<string>()
  const when = (value?: string) =>
    value
      ? new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
          new Date(value),
        )
      : ''
  const s = summary.data

  const run = async (action: () => Promise<unknown>, close: boolean) => {
    setError(undefined)
    try {
      await action()
      if (close) onClose()
    } catch (err) {
      setError(describeError(err))
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      closeLabel={t.close}
      title={fill(t.summaryStatusTitle, { name })}
    >
      <div className="space-y-3 text-sm">
        {s ? (
          <>
            {s.state === 'filling' ? (
              <p role="status">{fill(t.summaryFilling, { count: s.pendingRanges })}</p>
            ) : null}
            {s.state === 'failed' ? (
              <p role="alert" className="text-[var(--db-danger)]">
                {fill(t.summaryFailed, { error: s.error ?? '' })}
              </p>
            ) : null}
            {s.currentUpTo ? (
              <p>{fill(t.summaryCurrentUpTo, { time: when(s.currentUpTo) })}</p>
            ) : null}
            {s.frozenBefore ? <p>{fill(t.summaryFrozen, { time: when(s.frozenBefore) })}</p> : null}
          </>
        ) : (
          <p role="status">{t.loading}</p>
        )}
        {error ? (
          <p role="alert" className="text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        <p className="text-[var(--db-text-muted)]">{t.summaryDeleteConfirm}</p>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            className={button}
            disabled={refresh.isPending}
            onClick={() => run(() => refresh.mutateAsync(), false)}
          >
            {t.summaryRefresh}
          </button>
          <button
            type="button"
            className={`${button} text-[var(--db-danger)]`}
            disabled={remove.isPending}
            onClick={() => run(() => remove.mutateAsync(), true)}
          >
            {t.summaryDelete}
          </button>
        </div>
      </div>
    </Modal>
  )
}
