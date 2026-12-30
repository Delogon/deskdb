import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { FieldConversionPreview } from '../lib/api/generated'
import { fill, useI18n } from '../lib/i18n'
import { DependencyImpact } from './DependencyImpact'
import { buttonSecondary } from './ui/classes'

export interface FieldConversionSpec {
  type: string
  options?: Record<string, unknown>
}

export interface FieldConversionActions {
  preview: (spec: FieldConversionSpec) => Promise<FieldConversionPreview>
  confirm: (spec: FieldConversionSpec, token: string) => Promise<void>
}

interface FieldConversionProps {
  targets: readonly string[]
  typeLabel: (type: string) => string
  actions: FieldConversionActions
  onBack: () => void
  /** A suggested change: chosen from the start and previewed at once. */
  initial?: FieldConversionSpec
}

const inputClass =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]'
const secondaryButton = buttonSecondary
const primaryButton =
  'rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'

export function FieldConversion({
  targets,
  typeLabel,
  actions,
  onBack,
  initial,
}: FieldConversionProps) {
  const { t } = useI18n()
  const targetId = useId()
  const targetRef = useRef<HTMLSelectElement>(null)
  const formatId = useId()
  const precisionId = useId()
  const [type, setType] = useState(initial?.type ?? '')
  // The suggestion's own options, until the person chooses something else.
  const [suggested, setSuggested] = useState(initial)
  const [format, setFormat] = useState<'integer' | 'decimal'>('integer')
  const [precision, setPrecision] = useState(2)
  const [preview, setPreview] = useState<FieldConversionPreview | null>(null)
  const [pending, setPending] = useState(Boolean(initial))
  const [error, setError] = useState<string | null>(null)

  useEffect(() => targetRef.current?.focus(), [])

  const started = useRef(false)
  useEffect(() => {
    if (!initial || started.current) return
    started.current = true
    actions
      .preview(initial)
      .then(setPreview, (err) => setError(describeError(err)))
      .finally(() => setPending(false))
  }, [actions, initial])

  const samples = preview?.samples ?? []
  const spec: FieldConversionSpec = suggested ?? {
    type,
    ...(type === 'number'
      ? { options: { format, precision: format === 'integer' ? 0 : precision } }
      : {}),
  }

  const resetPreview = () => {
    setSuggested(undefined)
    setPreview(null)
    setError(null)
  }

  const handlePreview = async (e: FormEvent) => {
    e.preventDefault()
    if (!type || pending) return
    setPreview(null)
    setError(null)
    setPending(true)
    try {
      setPreview(await actions.preview(spec))
    } catch (err) {
      setError(describeError(err))
    } finally {
      setPending(false)
    }
  }

  const handleConfirm = async () => {
    if (!preview || preview.blockedReason || pending) return
    setError(null)
    setPending(true)
    try {
      await actions.confirm(spec, preview.token)
    } catch (err) {
      setPreview(null)
      setError(describeError(err))
    } finally {
      setPending(false)
    }
  }

  return (
    <form className="space-y-4" onSubmit={(e) => void handlePreview(e)}>
      <div className="max-h-[65vh] space-y-4 overflow-auto pr-1">
        <p className="text-sm text-[var(--db-text-muted)]">{t.fieldConversionSeparate}</p>
        <div>
          <label htmlFor={targetId} className="mb-1.5 block text-sm font-medium">
            {t.fieldConversionTarget}
          </label>
          <select
            id={targetId}
            ref={targetRef}
            className={inputClass}
            value={type}
            required
            disabled={pending}
            onChange={(e) => {
              setType(e.target.value)
              resetPreview()
            }}
          >
            <option value="">{t.fieldConversionChoose}</option>
            {targets.map((target) => (
              <option key={target} value={target}>
                {typeLabel(target)}
              </option>
            ))}
          </select>
        </div>
        {type === 'number' ? (
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label htmlFor={formatId} className="mb-1.5 block text-sm font-medium">
                {t.fieldNumberFormat}
              </label>
              <select
                id={formatId}
                className={inputClass}
                value={format}
                disabled={pending}
                onChange={(e) => {
                  setFormat(e.target.value === 'decimal' ? 'decimal' : 'integer')
                  resetPreview()
                }}
              >
                <option value="integer">{t.fieldConversionInteger}</option>
                <option value="decimal">{t.fieldConversionDecimal}</option>
              </select>
            </div>
            {format === 'decimal' ? (
              <div>
                <label htmlFor={precisionId} className="mb-1.5 block text-sm font-medium">
                  {t.fieldConversionPrecision}
                </label>
                <input
                  id={precisionId}
                  className={inputClass}
                  type="number"
                  min={0}
                  max={10}
                  step={1}
                  required
                  value={Number.isNaN(precision) ? '' : precision}
                  disabled={pending}
                  onChange={(e) => {
                    setPrecision(e.target.valueAsNumber)
                    resetPreview()
                  }}
                />
              </div>
            ) : null}
          </div>
        ) : null}
        {error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        {preview ? (
          <section
            aria-label={t.fieldConversionPreview}
            className="space-y-3 rounded-xl border border-[var(--db-border)] p-3"
          >
            <dl className="grid grid-cols-3 gap-3 text-xs">
              {[
                [t.fieldConversionConverted, preview.convertedRows],
                [t.fieldConversionEmpty, preview.emptyRows],
                [t.fieldConversionLost, preview.lossyRows],
              ].map(([label, count]) => (
                <div key={label} className="rounded-lg bg-[var(--db-surface-subtle)] px-2.5 py-2">
                  <dt className="text-[var(--db-text-muted)]">{label}</dt>
                  <dd className="text-lg font-semibold tabular-nums">{count}</dd>
                </div>
              ))}
            </dl>
            {preview.lossyRows > 0 ? (
              <p
                role="status"
                className="rounded-lg border border-[var(--db-warning)]/50 px-3 py-2 text-sm"
              >
                {preview.lossyRows === 1
                  ? t.fieldConversionWarningSingle
                  : fill(t.fieldConversionWarning, { count: preview.lossyRows })}
              </p>
            ) : null}
            {preview.background ? (
              <p role="status" className="text-sm">
                {t.fieldConversionBackground}
              </p>
            ) : null}
            {preview.defaultCleared ? (
              <p className="text-sm">{t.fieldConversionDefaultCleared}</p>
            ) : null}
            {preview.impact.total > 0 ? <DependencyImpact impact={preview.impact} /> : null}
            {preview.blockedReason ? (
              <p role="alert" className="text-sm text-[var(--db-danger)]">
                {preview.blockedReason}
              </p>
            ) : null}
            {samples.length > 0 ? (
              <table className="w-full table-fixed text-left text-xs">
                <caption className="sr-only">{t.fieldConversionExamples}</caption>
                <thead>
                  <tr className="text-[var(--db-text-muted)]">
                    <th scope="col" className="p-1.5">
                      {t.fieldConversionBefore}
                    </th>
                    <th scope="col" className="p-1.5">
                      {t.fieldConversionAfter}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {samples.map(({ recordId, before, after }) => (
                    <tr key={recordId} className="border-t border-[var(--db-border-subtle)]">
                      <td className="p-1.5 wrap-anywhere">{before}</td>
                      <td className="p-1.5 wrap-anywhere">
                        {after ?? t.fieldConversionValueCleared}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : null}
          </section>
        ) : null}
      </div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-[var(--db-border-subtle)] pt-3">
        <button type="button" className={secondaryButton} onClick={onBack} disabled={pending}>
          {t.cancel}
        </button>
        {preview ? (
          <button
            type="button"
            className={primaryButton}
            disabled={pending || Boolean(preview.blockedReason)}
            onClick={() => void handleConfirm()}
          >
            {pending ? t.saving : t.fieldConversionConfirm}
          </button>
        ) : (
          <button type="submit" className={primaryButton} disabled={pending || !type}>
            {pending ? t.loading : t.fieldConversionPreview}
          </button>
        )}
      </div>
    </form>
  )
}
