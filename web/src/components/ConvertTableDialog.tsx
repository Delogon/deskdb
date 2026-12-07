// M7-D15: converting a table to a time series or back. The dialog shows the
// pre-flight (what blocks it, what changes, what it needs), takes the choices
// and the typed name, and then follows the job until it ends.
import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import {
  type Conversion,
  type ConversionBlocker,
  type ConversionNote,
  type ConversionPreflight,
  type ConversionRequest,
  isLive,
  useConversionActions,
  useConversionPreflight,
  useTableConversion,
} from '../lib/api/tableConversion'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { count, sizeOf } from './tableHealthText'

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

const WIDTHS = ['day', 'week', 'month', 'year'] as const

function widthLabel(width: string, t: Messages): string {
  switch (width) {
    case 'day':
      return t.convertWidthDay
    case 'week':
      return t.convertWidthWeek
    case 'month':
      return t.convertWidthMonth
    case 'year':
      return t.convertWidthYear
    default:
      return width
  }
}

/** The words of a blocker, in the person's language; the server's text otherwise. */
export function blockerText(
  b: ConversionBlocker,
  p: ConversionPreflight,
  t: Messages,
  locale: string,
) {
  const key = `convertBlock_${b.kind}` as keyof Messages
  const template = t[key]
  if (typeof template !== 'string') return b.text
  return fill(template, {
    count: count(b.count ?? 0, locale),
    names: (b.names ?? []).join(', '),
    max: count(p.maxPartitions ?? 0, locale),
  })
}

/** The words of a note, in the person's language; the server's text otherwise. */
export function noteText(n: ConversionNote, t: Messages) {
  const template = t[`convertNote_${n.kind}` as keyof Messages]
  if (typeof template !== 'string') return n.text
  return fill(template, { names: (n.names ?? []).join(', ') })
}

function duration(seconds: number, t: Messages, locale: string) {
  if (seconds < 120) return fill(t.convertSeconds, { count: count(seconds, locale) })
  if (seconds < 7200) return fill(t.convertMinutes, { count: count(seconds / 60, locale) })
  return fill(t.convertHours, { count: count(seconds / 3600, locale) })
}

/** What a conversion is doing, in words. */
export function phaseText(c: Conversion, t: Messages, locale: string): string {
  switch (c.phase) {
    case 'queued':
      return t.convertPhaseQueued
    case 'snapshot':
      return t.convertPhaseSnapshot
    case 'block':
      return t.convertPhaseBlock
    case 'copy':
      return fill(t.convertPhaseCopy, {
        copied: count(c.copied, locale),
        total: count(c.total, locale),
      })
    case 'verify':
      return t.convertPhaseVerify
    case 'swapped':
      return t.convertPhaseSwapped
    case 'done':
      return t.convertPhaseDone
    case 'cancelled':
      return t.convertPhaseCancelled
    default:
      return fill(t.convertPhaseFailed, { error: c.error ?? '' })
  }
}

/** The progress of a conversion, with its cancel while that still undoes it. */
export function ConversionProgress({
  conversion,
  onCancel,
  cancelling,
}: {
  conversion: Conversion
  onCancel?: () => void
  cancelling?: boolean
}) {
  const { t, locale } = useI18n()
  const live = isLive(conversion)
  const views = conversion.result?.views ?? []
  return (
    <div className="space-y-3 text-sm">
      <p role="status">{phaseText(conversion, t, locale)}</p>
      {live ? (
        <progress
          className="w-full"
          max={100}
          value={conversion.percent}
          aria-label={t.convertProgress}
        />
      ) : null}
      {conversion.phase === 'done' && views.length > 0 ? (
        <div>
          <p className="font-medium">{t.convertViewsChanged}</p>
          <ul className="list-disc pl-5">
            {views.map((v) => (
              <li key={v.id}>
                {v.name}: {v.reason}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {conversion.phase === 'done' && (conversion.result?.indexes ?? 0) > 0 ? (
        <p>{fill(t.convertIndexes, { count: count(conversion.result.indexes ?? 0, locale) })}</p>
      ) : null}
      {live && onCancel && conversion.phase !== 'swapped' ? (
        <button
          type="button"
          className={`${button} text-[var(--db-danger)]`}
          onClick={onCancel}
          disabled={cancelling || conversion.cancelRequested}
        >
          {cancelling || conversion.cancelRequested ? t.convertCancelling : t.convertCancel}
        </button>
      ) : null}
    </div>
  )
}

interface ConvertTableDialogProps {
  tableId: string
  name: string
  onClose: () => void
}

/** The dialog of "Convert table". Mounted only while it is open. */
export function ConvertTableDialog({ tableId, name, onClose }: ConvertTableDialogProps) {
  const { t, locale } = useI18n()
  const latest = useTableConversion(tableId)
  const { start, cancel } = useConversionActions(tableId)
  const [request, setRequest] = useState<ConversionRequest>({})
  const [typed, setTyped] = useState('')
  const [started, setStarted] = useState(false)
  const ids = useId()
  const following = latest.data && (isLive(latest.data) || started) ? latest.data : undefined
  const preflight = useConversionPreflight(tableId, request)
  const p = preflight.data
  const toSeries = p?.direction !== 'to_standard'
  const title = fill(toSeries ? t.convertToSeriesTitle : t.convertToStandardTitle, { name })
  const error = start.error ?? cancel.error ?? (following ? undefined : preflight.error)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!p?.canStart || typed.trim() !== name || start.isPending) return
    // What the dialog shows is what starts, not what the server would
    // propose again by the time the job reads the table.
    const shown: ConversionRequest = toSeries
      ? {
          ...request,
          timeFieldId: request.timeFieldId ?? p.timeFieldId,
          width: request.width ?? p.width,
        }
      : request
    await start.mutateAsync({ ...shown, typedName: typed.trim() }).then(
      () => setStarted(true),
      () => undefined,
    )
  }

  const day = (iso?: string) => (iso ? new Date(iso).toLocaleDateString(locale) : '')

  return (
    <Modal open onClose={onClose} closeLabel={t.close} title={title} maxWidthClass="max-w-2xl">
      {following ? (
        <ConversionProgress
          conversion={following}
          onCancel={() => cancel.mutate()}
          cancelling={cancel.isPending}
        />
      ) : !p ? (
        <p role="status" className="text-sm">
          {preflight.isPending ? t.convertChecking : ''}
        </p>
      ) : (
        <form onSubmit={submit} className="space-y-4 text-sm">
          <p>{toSeries ? t.convertToSeriesIntro : t.convertToStandardIntro}</p>
          {toSeries ? (
            <div className="grid gap-3 sm:grid-cols-2">
              <label htmlFor={`${ids}-time`} className="block">
                {t.convertTimeField}
                <select
                  id={`${ids}-time`}
                  className={control}
                  value={request.timeFieldId ?? p.timeFieldId ?? ''}
                  onChange={(e) => setRequest({ ...request, timeFieldId: e.target.value })}
                >
                  {(p.timeFields ?? []).map((f) => (
                    <option key={f.id} value={f.id}>
                      {f.name}
                    </option>
                  ))}
                </select>
              </label>
              <label htmlFor={`${ids}-width`} className="block">
                {t.convertWidth}
                <select
                  id={`${ids}-width`}
                  className={control}
                  value={request.width ?? p.width ?? ''}
                  onChange={(e) => setRequest({ ...request, width: e.target.value })}
                >
                  {WIDTHS.map((w) => (
                    <option key={w} value={w}>
                      {w === p.proposedWidth
                        ? fill(t.convertWidthProposed, { width: widthLabel(w, t) })
                        : widthLabel(w, t)}
                    </option>
                  ))}
                </select>
              </label>
              {(p.seriesFields ?? []).length > 0 ? (
                <fieldset className="sm:col-span-2">
                  <legend>{t.convertSeriesFields}</legend>
                  <p className="text-[var(--db-text-muted)]">{t.convertSeriesHint}</p>
                  <div className="mt-1 flex flex-wrap gap-3">
                    {(p.seriesFields ?? []).map((f) => {
                      const chosen = (request.seriesFieldIds ?? []).includes(f.id)
                      return (
                        <label key={f.id} className="inline-flex items-center gap-1.5">
                          <input
                            type="checkbox"
                            checked={chosen}
                            onChange={() =>
                              setRequest({
                                ...request,
                                seriesFieldIds: chosen
                                  ? (request.seriesFieldIds ?? []).filter((id) => id !== f.id)
                                  : [...(request.seriesFieldIds ?? []), f.id],
                              })
                            }
                          />
                          {f.name}
                        </label>
                      )
                    })}
                  </div>
                </fieldset>
              ) : null}
              <label className="inline-flex items-center gap-1.5 sm:col-span-2">
                <input
                  type="checkbox"
                  checked={request.historyPerRecord ?? false}
                  onChange={(e) => setRequest({ ...request, historyPerRecord: e.target.checked })}
                />
                {t.convertHistory}
              </label>
            </div>
          ) : null}

          <div>
            <p className="font-medium">{t.convertFacts}</p>
            <ul className="list-disc pl-5">
              <li>
                {fill(t.convertRecords, {
                  count: count(p.records, locale),
                  trashed: count(p.trashed, locale),
                })}
              </li>
              {toSeries && p.from && p.to ? (
                <li>
                  {fill(t.convertSpan, {
                    from: day(p.from),
                    to: day(p.to),
                    partitions: count(p.partitions ?? 0, locale),
                    max: count(p.maxPartitions ?? 0, locale),
                  })}
                </li>
              ) : null}
              <li>
                {p.freeBytes >= 0
                  ? fill(t.convertSpace, {
                      need: sizeOf(p.needBytes, locale),
                      free: sizeOf(p.freeBytes, locale),
                    })
                  : fill(t.convertSpaceUnknown, { need: sizeOf(p.needBytes, locale) })}
              </li>
              <li>
                {fill(t.convertDuration, { duration: duration(p.estimatedSeconds, t, locale) })}
              </li>
            </ul>
          </div>

          {(p.blockers ?? []).length > 0 ? (
            <div role="alert">
              <p className="font-medium text-[var(--db-danger)]">{t.convertBlockers}</p>
              <ul className="list-disc pl-5">
                {(p.blockers ?? []).map((b) => (
                  <li key={`${b.kind}-${(b.fieldIds ?? []).join()}`}>
                    {blockerText(b, p, t, locale)}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          {(p.notes ?? []).length > 0 ? (
            <div>
              <p className="font-medium">{t.convertNotes}</p>
              <ul className="list-disc pl-5">
                {(p.notes ?? []).map((n) => (
                  <li key={n.kind}>{noteText(n, t)}</li>
                ))}
              </ul>
            </div>
          ) : null}

          {p.canStart ? (
            <label htmlFor={`${ids}-name`} className="block">
              {fill(t.convertTypeName, { name })}
              <input
                id={`${ids}-name`}
                className={control}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                autoComplete="off"
              />
            </label>
          ) : null}

          {error ? (
            <p role="alert" className="text-[var(--db-danger)]">
              {describeError(error)}
            </p>
          ) : null}

          <div className="flex justify-end gap-2">
            <button type="button" className={button} onClick={onClose}>
              {t.cancel}
            </button>
            <button
              type="submit"
              className={`${button} bg-[var(--db-accent-soft)] font-medium`}
              disabled={
                !p.canStart || typed.trim() !== name || start.isPending || preflight.isFetching
              }
            >
              {t.convertStart}
            </button>
          </div>
        </form>
      )}
      {following && error ? (
        <p role="alert" className="mt-3 text-sm text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
    </Modal>
  )
}
