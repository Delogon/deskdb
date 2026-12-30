import { ArrowLeft, FlaskConical, Pencil } from 'lucide-react'
import { useMemo, useState } from 'react'
import {
  type Automation,
  type AutomationRun,
  type AutomationTrigger,
  useAutomationRuns,
  useSampleRecords,
} from '../../lib/api/automations'
import { describe as describeError } from '../../lib/api/errors'
import { useWorkspaceMembers } from '../../lib/api/queries'
import { fill, useI18n } from '../../lib/i18n'
import type { BuilderContext } from './AutomationBuilder'
import { actionLabel, quietButton, runStatusLabel, smallInput } from './shared'
import { shownValue } from './ValueEditor'

export function TestPanel({
  trigger,
  table,
  ctx,
  pending,
  error,
  run,
  onTest,
}: {
  trigger: AutomationTrigger
  table: string | undefined
  ctx: BuilderContext
  pending: boolean
  error: unknown
  run: AutomationRun | null
  onTest: (recordId: string | undefined, body: unknown) => Promise<void>
}) {
  const { t } = useI18n()
  const samples = useSampleRecords(table)
  const [recordId, setRecordId] = useState('')
  const [body, setBody] = useState('{\n  "name": "Example"\n}')
  const [bodyError, setBodyError] = useState<string | null>(null)
  const primary = table ? ctx.fieldsOf(table)?.find((f) => f.isPrimary) : undefined

  const start = () => {
    let parsed: unknown
    if (trigger.type === 'webhook.received') {
      try {
        parsed = body.trim() ? JSON.parse(body) : undefined
      } catch {
        setBodyError(t.automationSampleBodyInvalid)
        return
      }
    }
    setBodyError(null)
    void onTest(recordId || undefined, parsed)
  }

  return (
    <section
      aria-label={t.automationTest}
      className="space-y-2 rounded-lg border border-dashed border-[var(--db-border)] p-3"
    >
      <h4 className="text-sm font-semibold">{t.automationTest}</h4>
      <p className="text-xs text-[var(--db-text-muted)]">{t.automationTestHint}</p>
      {table ? (
        <label className="block text-sm">
          <span className="mb-1 block text-xs font-medium">{t.automationSampleRecord}</span>
          <select
            value={recordId}
            onChange={(e) => setRecordId(e.target.value)}
            className={smallInput}
          >
            <option value="">{t.automationSampleFirst}</option>
            {(samples.data?.records ?? []).map((r) => (
              <option key={r.id} value={r.id}>
                {shownValue(primary ? r.values[primary.id] : undefined) || r.id}
              </option>
            ))}
          </select>
        </label>
      ) : null}
      {trigger.type === 'webhook.received' ? (
        <label className="block text-sm">
          <span className="mb-1 block text-xs font-medium">{t.automationSampleBody}</span>
          <textarea
            rows={4}
            value={body}
            onChange={(e) => setBody(e.target.value)}
            className={`${smallInput} w-full font-mono`}
          />
        </label>
      ) : null}
      {bodyError || error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {bodyError ?? describeError(error)}
        </p>
      ) : null}
      <button type="button" className={quietButton} disabled={pending} onClick={start}>
        <FlaskConical aria-hidden="true" className="h-3.5 w-3.5" />
        {t.automationRunTest}
      </button>
      {run ? (
        <div role="status" aria-live="polite">
          <RunDetail run={run} members={ctx.members} />
        </div>
      ) : null}
    </section>
  )
}

export function RunHistory({
  automation,
  workspaceId,
  onBack,
  onEdit,
}: {
  automation: Automation
  workspaceId: string | undefined
  onBack: () => void
  onEdit: () => void
}) {
  const { t, locale } = useI18n()
  const runs = useAutomationRuns(automation.id)
  const members = useWorkspaceMembers(workspaceId).data ?? []
  const [openId, setOpenId] = useState<string | null>(null)
  const time = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' }),
    [locale],
  )
  return (
    <section>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <button type="button" onClick={onBack} className={quietButton}>
          <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
          {t.automations}
        </button>
        <h3 className="min-w-0 flex-1 truncate text-sm font-semibold">
          {fill(t.automationRunsOf, { name: automation.name })}
        </h3>
        <button type="button" onClick={onEdit} className={quietButton}>
          <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
          {t.automationOpenBuilder}
        </button>
      </div>
      {runs.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(runs.error)}
        </p>
      ) : null}
      {runs.data && (runs.data.runs ?? []).length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.automationNoRuns}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(runs.data?.runs ?? []).map((r) => (
          <li key={r.id} className="py-2">
            <button
              type="button"
              aria-expanded={openId === r.id}
              onClick={() => setOpenId(openId === r.id ? null : r.id)}
              className="flex w-full items-center justify-between gap-3 rounded text-left text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              <span className="min-w-0 truncate">
                <span
                  className={
                    r.status === 'failed' ? 'font-medium text-[var(--db-danger)]' : 'font-medium'
                  }
                >
                  {runStatusLabel(r.status, t)}
                </span>
                {r.test ? (
                  <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs text-[var(--db-text-muted)]">
                    {t.automationTestBadge}
                  </span>
                ) : null}
                <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                  {time.format(new Date(r.createdAt))}
                  <PressedBy run={r} members={members} />
                </span>
              </span>
              <span className="shrink-0 text-xs text-[var(--db-text-muted)]">
                {fill(t.automationStepCount, { n: r.steps?.length ?? 0 })}
                {r.durationMs != null ? ` · ${r.durationMs} ms` : ''}
              </span>
            </button>
            {openId === r.id ? <RunDetail run={r} members={members} /> : null}
          </li>
        ))}
      </ul>
    </section>
  )
}

type Members = BuilderContext['members']

/** Who pressed the button that started the run, for button triggers. */
function PressedBy({ run, members }: { run: AutomationRun; members: Members }) {
  const { t } = useI18n()
  const id = run.trigger.pressedBy
  if (typeof id !== 'string') return null
  const name = members.find((m) => m.id === id)?.name ?? t.automationPressedByUnknown
  return <> · {fill(t.automationPressedBy, { name })}</>
}

export function RunDetail({ run, members }: { run: AutomationRun; members: Members }) {
  const { t } = useI18n()
  return (
    <div className="mt-2 space-y-2 rounded-md bg-[var(--db-surface-muted)] p-2 text-xs">
      <p>
        <span
          className={
            run.status === 'failed' ? 'font-medium text-[var(--db-danger)]' : 'font-medium'
          }
        >
          {runStatusLabel(run.status, t)}
        </span>
        {run.test ? ` · ${t.automationTestBadge}` : ''}
        {run.depth ? ` · ${fill(t.automationRunDepth, { n: run.depth })}` : ''}
        <PressedBy run={run} members={members} />
      </p>
      {run.error ? <p className="text-[var(--db-danger)]">{run.error}</p> : null}
      <ol className="space-y-1.5">
        {(run.steps ?? []).map((s) => (
          <li key={s.index} className="rounded bg-[var(--db-bg)] p-1.5">
            <p>
              <span className="font-medium">
                {fill(t.automationStep, { n: s.index + 1 })}: {actionLabel(s.type, t)}
              </span>{' '}
              ·{' '}
              <span className={s.status === 'failed' ? 'text-[var(--db-danger)]' : ''}>
                {runStatusLabel(s.status, t)}
              </span>{' '}
              · {s.durationMs} ms
            </p>
            {s.error ? <p className="text-[var(--db-danger)]">{s.error}</p> : null}
            {s.input !== undefined ? (
              <details>
                <summary className="cursor-pointer">{t.automationStepInput}</summary>
                <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-all font-mono">
                  {JSON.stringify(s.input, null, 2)}
                </pre>
              </details>
            ) : null}
            {s.output !== undefined ? (
              <details>
                <summary className="cursor-pointer">{t.automationStepOutput}</summary>
                <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-all font-mono">
                  {JSON.stringify(s.output, null, 2)}
                </pre>
              </details>
            ) : null}
          </li>
        ))}
      </ol>
      <details>
        <summary className="cursor-pointer">{t.automationTriggerData}</summary>
        <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-all font-mono">
          {JSON.stringify(run.trigger, null, 2)}
        </pre>
      </details>
    </div>
  )
}
