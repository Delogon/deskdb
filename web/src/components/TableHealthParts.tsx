import { CircleAlert, CircleCheck, Info } from 'lucide-react'
import { lazy, Suspense } from 'react'
import type { FindingView, HeavyStatus } from '../lib/api/tableHealth'
import { fill, useI18n } from '../lib/i18n'
import { describeSuggestion } from './tableHealthSuggestions'
import { describeFinding, jobKindLabel } from './tableHealthText'

// M8-P17: loaded with the first such finding, with its own catalogue.
const RelationFinding = lazy(() => import('./RelationFinding'))

const smallButton =
  'inline-flex min-h-7 items-center rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

const severityIcon = { info: Info, advice: CircleCheck, attention: CircleAlert } as const

/**
 * One finding in plain words, with its evidence and, for a person who may
 * change the schema, the button of its action and a way to dismiss it.
 */
export function FindingItem({
  finding,
  tableName,
  canAct,
  pending,
  onApply,
  onDismiss,
}: {
  finding: FindingView
  tableName: string
  canAct: boolean
  pending: boolean
  onApply?: (f: FindingView) => void
  onDismiss?: (f: FindingView) => void
}) {
  const { t, locale } = useI18n()
  if (finding.kind === 'links.reference_candidate' || finding.kind === 'links.lookup_candidate') {
    return (
      <Suspense>
        <RelationFinding
          finding={finding}
          canAct={canAct}
          pending={pending}
          onDismiss={onDismiss}
        />
      </Suspense>
    )
  }
  // Suggestions have their words in a catalogue that only this list loads.
  const text = describeSuggestion(finding, t, locale) ?? describeFinding(finding, t, locale)
  const Icon = severityIcon[finding.severity]
  const severity = {
    info: t.healthSeverityInfo,
    advice: t.healthSeverityAdvice,
    attention: t.healthSeverityAttention,
  }[finding.severity]
  const fields = (finding.fields ?? []).map((f) => f.name).filter(Boolean)
  return (
    <li
      className={`rounded-lg border px-3 py-2 text-sm ${
        finding.severity === 'attention'
          ? 'border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)]'
          : 'border-[var(--db-border-subtle)] bg-[var(--db-surface)]'
      } ${finding.dismissed ? 'opacity-60' : ''}`}
    >
      <div className="flex items-start gap-2">
        <Icon aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
        <div className="min-w-0 flex-1">
          <p className="font-medium">
            {text.title} <span className="sr-only">({severity})</span>
          </p>
          {text.body ? <p className="mt-0.5">{text.body}</p> : null}
          {text.points.length > 0 ? (
            <ul className="mt-1 list-disc space-y-0.5 pl-5">
              {text.points.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          ) : null}
          {text.link ? (
            <p className="mt-1">
              <a
                href={text.link.href}
                target="_blank"
                rel="noreferrer noopener"
                className="text-[var(--db-accent)] underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                {text.link.label}
              </a>
            </p>
          ) : null}
          {fields.length > 0 ? (
            <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
              {fill(t.healthAboutFields, { fields: fields.join(', ') })}
            </p>
          ) : null}
          {finding.dismissed ? (
            <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">{t.healthDismissedNote}</p>
          ) : null}
        </div>
        {canAct && !finding.dismissed ? (
          <div className="flex shrink-0 flex-wrap justify-end gap-1.5">
            {finding.action && onApply ? (
              <button
                type="button"
                className={smallButton}
                disabled={pending}
                aria-label={fill(t.healthApplyLabel, { finding: text.title, table: tableName })}
                onClick={() => onApply(finding)}
              >
                {t.healthApply}
              </button>
            ) : null}
            {onDismiss ? (
              <button
                type="button"
                className={smallButton}
                disabled={pending}
                aria-label={fill(t.healthDismissLabel, { finding: text.title, table: tableName })}
                onClick={() => onDismiss(finding)}
              >
                {t.healthDismiss}
              </button>
            ) : null}
          </div>
        ) : null}
      </div>
    </li>
  )
}

/** Running and waiting heavy jobs with their progress and a cancel button. */
export function JobList({
  jobs,
  canCancel,
  pending,
  onCancel,
}: {
  jobs: readonly HeavyStatus[]
  canCancel: boolean
  pending: boolean
  onCancel: (job: HeavyStatus) => void
}) {
  const { t } = useI18n()
  return (
    <ul className="space-y-1.5">
      {jobs.map((job) => {
        const label = jobKindLabel(job.kind, t)
        const known = job.total > 0
        return (
          <li
            key={job.id}
            className="flex flex-wrap items-center gap-3 rounded-lg border border-[var(--db-border-subtle)] bg-[var(--db-surface)] px-3 py-2 text-sm"
          >
            <span className="font-medium">{label}</span>
            <span className="text-[var(--db-text-muted)]">
              {job.state === 'queued' ? t.healthJobQueued : t.healthJobRunning}
            </span>
            {known ? (
              <>
                <progress
                  className="h-2 w-40"
                  max={job.total}
                  value={Math.min(job.done, job.total)}
                  aria-label={label}
                />
                <span className="text-xs tabular-nums text-[var(--db-text-muted)]">
                  {fill(t.healthJobWorking, {
                    phase: job.phase || label,
                    done: job.done,
                    total: job.total,
                  })}
                </span>
              </>
            ) : null}
            {canCancel ? (
              <button
                type="button"
                className={`${smallButton} ml-auto`}
                disabled={pending || job.cancelRequested}
                aria-label={fill(t.healthJobCancelLabel, { kind: label })}
                onClick={() => onCancel(job)}
              >
                {job.cancelRequested ? t.healthJobCancelling : t.healthJobCancel}
              </button>
            ) : null}
          </li>
        )
      })}
    </ul>
  )
}
