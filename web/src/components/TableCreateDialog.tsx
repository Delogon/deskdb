import { type FormEvent, useEffect, useId, useState } from 'react'
import type { NewSeriesField, NewTableStorage } from '../lib/api/generated'
import { useI18n } from '../lib/i18n'
import { looksLikeLogName } from '../lib/shapeHint'
import { Modal } from './Modal'

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

const input =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]'

type SeriesType = NewSeriesField['type']

interface SeriesDraft {
  key: number
  name: string
  type: SeriesType
}

interface TableCreateDialogProps {
  open: boolean
  onClose: () => void
  /** A change is under way: the form waits for it. */
  pending?: boolean
  /** What the server said when it refused the last name. */
  error?: string
  /**
   * Creates the table and closes the dialog when it succeeded. storage is
   * set for a time series table (M7-D07).
   */
  onCreate: (name: string, storage?: NewTableStorage) => Promise<void>
}

/** Asks for a name, and whether the table is a time series, and creates it. */
export function TableCreateDialog({
  open,
  onClose,
  pending = false,
  error,
  onCreate,
}: TableCreateDialogProps) {
  const { t } = useI18n()
  const [name, setName] = useState('')
  const [timeSeries, setTimeSeries] = useState(false)
  const [timeName, setTimeName] = useState('')
  const [series, setSeries] = useState<SeriesDraft[]>([])
  const [nextKey, setNextKey] = useState(1)
  const nameId = useId()
  const timeId = useId()
  const kindName = useId()

  // Every opening starts with an empty, standard table.
  useEffect(() => {
    if (open) {
      setName('')
      setTimeSeries(false)
      setTimeName('')
      setSeries([{ key: 0, name: '', type: 'text' }])
    }
  }, [open])

  const storage = (): NewTableStorage | undefined => {
    if (!timeSeries) return undefined
    return {
      kind: 'time_series',
      timeFieldName: timeName.trim() || t.timeSeriesTimeDefault,
      seriesFields: series
        .filter((s) => s.name.trim())
        .map((s) => ({ name: s.name.trim(), type: s.type })),
    }
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const trimmed = name.trim()
    if (!trimmed || pending) return
    await onCreate(trimmed, storage())
  }

  const change = (key: number, patch: Partial<SeriesDraft>) =>
    setSeries((all) => all.map((s) => (s.key === key ? { ...s, ...patch } : s)))

  const typeLabel: Record<SeriesType, string> = {
    text: t.timeSeriesTypeText,
    singleSelect: t.timeSeriesTypeSelect,
    number: t.timeSeriesTypeNumber,
    reference: t.timeSeriesTypeReference,
  }

  return (
    <Modal open={open} onClose={onClose} title={t.createTableTitle} closeLabel={t.close}>
      <form onSubmit={submit} className="space-y-4">
        {error ? (
          <div
            role="alert"
            className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
          >
            {error}
          </div>
        ) : null}

        <div>
          <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
            {t.tableName}
          </label>
          <input
            id={nameId}
            type="text"
            required
            maxLength={120}
            value={name}
            onChange={(event) => setName(event.target.value)}
            className={input}
          />
        </div>

        {/* M7-D17: a table named like a log of readings is offered the time series type, once */}
        {!timeSeries && looksLikeLogName(name) ? (
          <p className="flex flex-wrap items-center gap-2 text-xs text-[var(--db-text-muted)]">
            {t.tableHintTimeSeries}
            <button
              type="button"
              className="font-medium text-[var(--db-accent)] underline"
              onClick={() => setTimeSeries(true)}
            >
              {t.tableHintTimeSeriesAction}
            </button>
          </p>
        ) : null}

        {/* M7-D07: a time series table */}
        <fieldset className="space-y-2">
          <legend className="mb-1.5 text-sm font-medium">{t.tableKind}</legend>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="radio"
              name={kindName}
              checked={!timeSeries}
              onChange={() => setTimeSeries(false)}
            />
            {t.tableKindStandard}
          </label>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="radio"
              name={kindName}
              checked={timeSeries}
              onChange={() => setTimeSeries(true)}
            />
            {t.tableKindTimeSeries}
          </label>
        </fieldset>

        {timeSeries ? (
          <div className="space-y-3 rounded-lg border border-[var(--db-border)] p-3">
            <p className="text-sm text-[var(--db-text-muted)]">{t.timeSeriesExplain}</p>
            <p className="text-sm text-[var(--db-text-muted)]">{t.timeSeriesLimits}</p>
            <div>
              <label htmlFor={timeId} className="mb-1.5 block text-sm font-medium">
                {t.timeSeriesTimeField}
              </label>
              <input
                id={timeId}
                type="text"
                maxLength={120}
                placeholder={t.timeSeriesTimeDefault}
                value={timeName}
                onChange={(event) => setTimeName(event.target.value)}
                className={input}
              />
            </div>
            <div>
              <div className="mb-1.5 text-sm font-medium">{t.timeSeriesSeriesFields}</div>
              <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.timeSeriesSeriesHelp}</p>
              <ul className="space-y-2">
                {series.map((s, i) => (
                  <li key={s.key} className="flex items-center gap-2">
                    <input
                      type="text"
                      maxLength={120}
                      aria-label={t.timeSeriesSeriesName.replace('{n}', String(i + 1))}
                      value={s.name}
                      onChange={(event) => change(s.key, { name: event.target.value })}
                      className={input}
                    />
                    <select
                      aria-label={t.timeSeriesSeriesType.replace('{n}', String(i + 1))}
                      value={s.type}
                      onChange={(event) =>
                        change(s.key, { type: event.target.value as SeriesType })
                      }
                      className="rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-2 text-sm"
                    >
                      {(['text', 'singleSelect', 'number'] as const).map((type) => (
                        <option key={type} value={type}>
                          {typeLabel[type]}
                        </option>
                      ))}
                    </select>
                    <button
                      type="button"
                      className={button}
                      onClick={() => setSeries((all) => all.filter((x) => x.key !== s.key))}
                    >
                      {t.timeSeriesRemoveSeries}
                    </button>
                  </li>
                ))}
              </ul>
              <button
                type="button"
                className={`${button} mt-2`}
                onClick={() => {
                  setSeries((all) => [...all, { key: nextKey, name: '', type: 'text' }])
                  setNextKey((k) => k + 1)
                }}
              >
                {t.timeSeriesAddSeries}
              </button>
            </div>
          </div>
        ) : null}

        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className={button}>
            {t.cancel}
          </button>
          <button
            type="submit"
            disabled={pending}
            className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.create}
          </button>
        </div>
      </form>
    </Modal>
  )
}
