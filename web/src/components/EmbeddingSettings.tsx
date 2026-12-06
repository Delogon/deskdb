import { useState } from 'react'
import {
  useChangeFieldEmbedding,
  useFieldEmbedding,
  useFieldEmbeddingEstimate,
} from '../lib/api/embeddings'
import { describe as describeError } from '../lib/api/errors'
import type { EmbeddingStatus } from '../lib/api/generated'
import { fill, formatNumber, useI18n } from '../lib/i18n'

const action =
  'rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

type Reason = NonNullable<EmbeddingStatus['pausedReason']>

/**
 * "Searchable by meaning" in the settings of a text or long-text field (M7-D12).
 * Switching it on shows what is sent to the AI provider, the estimate and, for
 * a personal field, a confirmation that the workspace must allow; then the
 * vectors are made in the background and their progress is shown here.
 */
export function EmbeddingSettings({ fieldId, fieldType }: { fieldId: string; fieldType: string }) {
  const { t, locale } = useI18n()
  const textField = fieldType === 'text' || fieldType === 'longText'
  const status = useFieldEmbedding(textField ? fieldId : undefined)
  const [asking, setAsking] = useState(false)
  const [personalOk, setPersonalOk] = useState(false)
  const estimate = useFieldEmbeddingEstimate(fieldId, asking)
  const change = useChangeFieldEmbedding(fieldId)
  const st = status.data
  if (!textField || !st) return null

  const n = (v: number) => formatNumber(locale, v)
  const reasons: Record<Reason, string> = {
    budget: t.embeddingPausedBudget,
    provider: t.embeddingPausedProvider,
    extension: t.embeddingPausedExtension,
    model: t.embeddingPausedModel,
    person: t.embeddingPausedPerson,
  }
  const close = () => {
    setAsking(false)
    setPersonalOk(false)
  }
  const est = estimate.data
  const needsPersonal = Boolean(est?.personal)

  let body: React.ReactNode
  if (!st.enabled && !st.available) {
    body = <p className="text-[var(--db-text-muted)]">{st.missingText ?? t.embeddingUnavailable}</p>
  } else if (asking) {
    body = (
      <div role="dialog" aria-label={t.embeddingConsentTitle} className="space-y-2">
        <p className="font-medium">{t.embeddingConsentTitle}</p>
        {estimate.isPending ? <p role="status">{t.loading}</p> : null}
        {est ? (
          <>
            <p>{t.embeddingConsentIntro}</p>
            <ul className="list-disc ps-5">
              {(est.sends ?? []).map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
            <p>
              {fill(t.embeddingEstimate, {
                records: n(est.records),
                characters: n(est.characters),
              })}
              {est.counted ? '' : ` ${t.embeddingEstimateRough}`}
            </p>
            {est.cost != null ? (
              <p>
                {fill(t.embeddingCost, {
                  cost: formatNumber(locale, est.cost, { style: 'currency', currency: 'USD' }),
                })}
              </p>
            ) : (
              <p>{t.embeddingCostUnknown}</p>
            )}
            {est.budgetShare != null ? (
              <p>
                {fill(t.embeddingBudgetShare, {
                  share: formatNumber(locale, est.budgetShare, {
                    style: 'percent',
                    maximumFractionDigits: 1,
                  }),
                })}
              </p>
            ) : null}
            <p className="text-[var(--db-text-muted)]">
              {est.redaction ? t.embeddingRedactionOn : t.embeddingRedactionOff}
            </p>
            {needsPersonal ? (
              est.personalAllowed ? (
                <label className="flex items-start gap-2">
                  <input
                    type="checkbox"
                    checked={personalOk}
                    onChange={(e) => setPersonalOk(e.target.checked)}
                  />
                  <span>{t.embeddingPersonalConfirm}</span>
                </label>
              ) : (
                <p>{t.embeddingPersonalRefused}</p>
              )
            ) : null}
            <div className="flex gap-2">
              <button
                type="button"
                className={action}
                disabled={
                  change.isPending ||
                  !est.available ||
                  (needsPersonal && (!est.personalAllowed || !personalOk))
                }
                onClick={() =>
                  change.mutate(
                    { kind: 'enable', personalConfirmed: personalOk },
                    { onSuccess: close },
                  )
                }
              >
                {t.embeddingConsentAccept}
              </button>
              <button type="button" className={action} onClick={close}>
                {t.cancel}
              </button>
            </div>
          </>
        ) : null}
        {estimate.error ? (
          <p role="alert" className="text-[var(--db-danger)]">
            {describeError(estimate.error)}
          </p>
        ) : null}
      </div>
    )
  } else if (!st.enabled) {
    body = (
      <>
        <p className="text-[var(--db-text-muted)]">{t.embeddingOffHint}</p>
        <button type="button" className={action} onClick={() => setAsking(true)}>
          {t.embeddingEnable}
        </button>
      </>
    )
  } else {
    const paused = st.state === 'paused' || st.state === 'failed'
    body = (
      <>
        <p role="status">
          {st.state === 'ready'
            ? fill(t.embeddingReady, { done: n(st.recordsDone) })
            : fill(t.embeddingProgress, { done: n(st.recordsDone), total: n(st.recordsTotal) })}
        </p>
        {st.model ? (
          <p className="text-[var(--db-text-muted)]">
            {fill(t.embeddingModel, { model: st.model })}
          </p>
        ) : null}
        {paused && st.pausedReason ? <p>{reasons[st.pausedReason]}</p> : null}
        {st.lastError ? <p className="text-[var(--db-text-muted)]">{st.lastError}</p> : null}
        {st.replacing ? (
          <p>
            {fill(t.embeddingReplacing, {
              model: st.replacing.model,
              done: n(st.replacing.recordsDone),
              total: n(st.replacing.recordsTotal),
            })}
            {st.replacing.pausedReason ? ` ${reasons[st.replacing.pausedReason]}` : ''}
          </p>
        ) : st.available && st.currentModel && st.model && st.currentModel !== st.model ? (
          <div className="space-y-1">
            <p>{fill(t.embeddingModelChanged, { model: st.currentModel })}</p>
            <button type="button" className={action} onClick={() => setAsking(true)}>
              {t.embeddingReembed}
            </button>
          </div>
        ) : null}
        <div className="flex gap-2">
          {paused || st.replacing?.pausedReason ? (
            <button
              type="button"
              className={action}
              disabled={change.isPending}
              onClick={() => change.mutate({ kind: 'resume' })}
            >
              {t.embeddingResume}
            </button>
          ) : st.state === 'backfilling' || st.replacing ? (
            <button
              type="button"
              className={action}
              disabled={change.isPending}
              onClick={() => change.mutate({ kind: 'pause' })}
            >
              {t.embeddingPause}
            </button>
          ) : null}
          <button
            type="button"
            className={action}
            disabled={change.isPending}
            onClick={() => change.mutate({ kind: 'disable' })}
          >
            {t.embeddingDisable}
          </button>
        </div>
      </>
    )
  }

  return (
    <section
      aria-label={t.embeddingHeading}
      className="space-y-2 rounded-lg border border-[var(--db-border-subtle)] p-3 text-sm"
    >
      <h3 className="font-medium">{t.embeddingHeading}</h3>
      {body}
      {change.error ? (
        <p role="alert" className="text-[var(--db-danger)]">
          {describeError(change.error)}
        </p>
      ) : null}
    </section>
  )
}
