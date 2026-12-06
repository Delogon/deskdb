import { useQueryClient } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useUndoChange } from '../lib/api/changes'
import { describe as describeError } from '../lib/api/errors'
import { useBulkJob, useCancelBulk } from '../lib/api/largeTable'
import { fill, useI18n } from '../lib/i18n'

const button =
  'inline-flex min-h-7 items-center rounded-md border border-[var(--db-border)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

interface BulkJobStatusProps {
  tableId: string
  jobId: string
  onClose: () => void
}

/**
 * The progress of an edit or delete over a filter: how many records it has
 * changed, a button to stop it, and, when it ended, one button to undo all of
 * it as the single change it is.
 */
export function BulkJobStatus({ tableId, jobId, onClose }: BulkJobStatusProps) {
  const { t, locale } = useI18n()
  const queryClient = useQueryClient()
  const job = useBulkJob(tableId, jobId)
  const cancel = useCancelBulk(tableId)
  const undo = useUndoChange(jobId)
  const data = job.data
  const n = (v: number) => new Intl.NumberFormat(locale).format(v)

  if (job.error) {
    return (
      <div role="alert" className="border-b border-[var(--db-border)] px-3 py-1.5 text-xs">
        {describeError(job.error)}
      </div>
    )
  }
  if (!data) return null
  const running = data.state === 'running'
  const percent = data.total > 0 ? Math.min(100, Math.round((data.done / data.total) * 100)) : 0
  const counts = { done: n(data.done), total: n(data.total) }
  let text = fill(t.largeBulkRunning, counts)
  if (data.state === 'done') text = fill(t.largeBulkDone, counts)
  if (data.state === 'cancelled') text = fill(t.largeBulkCancelled, counts)
  if (data.state === 'failed')
    text = fill(t.largeBulkFailed, { ...counts, error: data.error ?? '' })

  return (
    <div
      role="status"
      aria-live="polite"
      className="flex flex-wrap items-center gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 py-1.5 text-xs"
    >
      <span className="tabular-nums">{text}</span>
      {running ? (
        <progress
          className="h-1.5 w-40"
          max={100}
          value={percent}
          aria-label={t.largeBulkProgress}
        />
      ) : null}
      {running ? (
        <button
          type="button"
          className={button}
          disabled={cancel.isPending}
          onClick={() => cancel.mutate(jobId)}
        >
          {t.largeBulkStop}
        </button>
      ) : null}
      {!running && data.done > 0 && !undo.isSuccess ? (
        <button
          type="button"
          className={button}
          disabled={undo.isPending}
          onClick={() =>
            undo.mutate(false, {
              onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['records'] }),
            })
          }
        >
          {t.largeBulkUndo}
        </button>
      ) : null}
      {undo.isSuccess ? <span>{t.largeBulkUndone}</span> : null}
      {undo.error ? <span role="alert">{describeError(undo.error)}</span> : null}
      {!running ? (
        <button type="button" aria-label={t.largeBulkDismiss} className={button} onClick={onClose}>
          <X aria-hidden="true" size={12} />
        </button>
      ) : null}
    </div>
  )
}
