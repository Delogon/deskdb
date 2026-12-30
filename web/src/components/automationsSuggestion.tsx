// A suggested automation in table health (M8-P19): what people keep doing by
// hand, the numbers, a dry run, and the button that creates the automation
// turned off. Loaded on demand, with its own texts.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { describe as describeError, unwrap, unwrapEmpty } from '../lib/api/errors'
import {
  acceptAutomationSuggestion,
  previewAutomationSuggestion,
  undoAutomationSuggestion,
} from '../lib/api/generated'
import { type FindingView, healthKeys } from '../lib/api/tableHealth'
import { fill, useI18n } from '../lib/i18n'
import { type SuggestionMessages, useSuggestionText } from '../locales/suggestions'

const button =
  'inline-flex min-h-7 items-center rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

const str = (v: unknown) => String(v ?? '')

/** A value as the sentence names it: an option's name, or what kind it is. */
function valueText(set: unknown, name: unknown, s: SuggestionMessages): string {
  const words: Record<string, string> = {
    today: s.autoSetToday,
    now: s.autoSetNow,
    actor: s.autoSetActor,
    creator: s.autoSetCreator,
    checked: s.autoSetChecked,
    unchecked: s.autoSetUnchecked,
    member: s.autoSetMember,
  }
  return words[str(set)] ?? `“${str(name)}”`
}

export function suggestionWords(ev: Record<string, unknown>, s: SuggestionMessages) {
  const numbers = {
    cases: str(ev.cases),
    total: str(ev.total),
    days: str(ev.days),
    people: str(ev.people),
  }
  const set = valueText(ev.set, ev.value, s)
  switch (ev.pattern) {
    case 'followup':
      return {
        title: fill(ev.triggerSet === 'option' ? s.autoFollowUp : s.autoFollowUpCheck, {
          trigger: str(ev.triggerField),
          value: valueText(ev.triggerSet, ev.triggerValue, s),
          field: str(ev.field),
          set,
        }),
        numbers: fill(s.autoCases, numbers),
      }
    case 'default':
      return {
        title: fill(s.autoDefault, { field: str(ev.field), set }),
        numbers: fill(s.autoCasesDefault, numbers),
      }
    case 'reminder':
      return {
        title: fill(s.autoReminder, { date: str(ev.dateField) }),
        numbers: fill(s.autoCasesReminder, numbers),
      }
    default:
      return { title: s.autoForm, numbers: fill(s.autoCasesForm, numbers) }
  }
}

/** What the builder says about a schedule that runs for each due record. */
export function DueNote() {
  return <p className="text-sm text-[var(--db-text-muted)]">{useSuggestionText().autoDueNote}</p>
}

export default function AutomationSuggestion({
  finding,
  baseId,
  tableId,
  canAct,
  pending,
  onDismiss,
}: {
  finding: FindingView
  baseId: string
  tableId: string
  canAct: boolean
  pending: boolean
  onDismiss: () => void
}) {
  const { locale } = useI18n()
  const s = useSuggestionText()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const ev = (finding.evidence ?? {}) as Record<string, unknown>
  const { title, numbers } = suggestionWords(ev, s)
  const path = {
    baseId,
    tableId,
    key: finding.kind.slice('automation.candidate.'.length),
  }

  const preview = useQuery({
    queryKey: ['automation-suggestion', tableId, path.key],
    enabled: open,
    queryFn: async () => unwrap(previewAutomationSuggestion({ path })),
  })
  const accept = useMutation({
    mutationFn: async () =>
      unwrap(
        acceptAutomationSuggestion({
          path,
          body: { name: title.slice(0, 200) },
        }),
      ),
    onSuccess: async (made) => {
      if (!made.automationId) return
      // The builder opens on it, for review. It stays off until turned on.
      await queryClient.invalidateQueries({ queryKey: ['automations'] })
      void queryClient.invalidateQueries({ queryKey: healthKeys.base(baseId) })
      void navigate({
        to: '/bases/$baseId',
        params: { baseId },
        search: { automation: made.automationId },
      })
    },
  })
  const undo = useMutation({
    mutationFn: async () => {
      await unwrapEmpty(undoAutomationSuggestion({ path }))
    },
    onSuccess: () => accept.reset(),
  })
  const busy = pending || accept.isPending || undo.isPending
  const applied = Boolean(accept.data?.fieldId)
  const error = preview.error ?? accept.error ?? undo.error

  return (
    <li className="rounded-lg border border-[var(--db-border-subtle)] bg-[var(--db-surface)] px-3 py-2 text-sm">
      <p className="font-medium">{title}</p>
      <p className="mt-0.5">{numbers}</p>
      {open && preview.data ? (
        <div className="mt-1">
          <p>
            {fill(s.autoPreviewCount, {
              count: preview.data.count.toLocaleString(locale),
            })}
          </p>
          <ul className="mt-0.5 list-disc pl-5">
            {preview.data.records.map((r) => (
              <li key={r.id} className="break-words">
                {r.label || s.autoPreviewNoLabel}
              </li>
            ))}
          </ul>
          {preview.data.recipients.length > 0 ? (
            <p>
              {fill(s.autoPreviewRecipients, {
                names: preview.data.recipients.map((m) => m.name).join(', '),
              })}
            </p>
          ) : null}
        </div>
      ) : null}
      {error ? (
        <p role="alert" className="mt-1 text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {applied ? (
        <p role="status" className="mt-1">
          {s.autoApplied}
        </p>
      ) : null}
      {canAct && !finding.dismissed ? (
        <div className="mt-1.5 flex flex-wrap gap-1.5">
          {applied ? (
            <button type="button" className={button} disabled={busy} onClick={() => undo.mutate()}>
              {s.autoUndo}
            </button>
          ) : (
            <>
              <button
                type="button"
                className={button}
                aria-expanded={open}
                onClick={() => setOpen(!open)}
              >
                {s.autoPreview}
              </button>
              <button
                type="button"
                className={button}
                disabled={busy}
                onClick={() => accept.mutate()}
              >
                {ev.asDefault ? s.autoApplyDefault : s.autoCreate}
              </button>
              <button type="button" className={button} disabled={busy} onClick={onDismiss}>
                {s.autoDismiss}
              </button>
            </>
          )}
        </div>
      ) : null}
    </li>
  )
}
