// M8-P20: the Suggestions tab of table health. Every suggestion of a base,
// grouped by table, with its reasons in numbers, a preview, "Apply" and the two
// ways to hide it. The server only sends those the person can act on.
// Loaded on demand.
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { lazy, type ReactNode, Suspense, useMemo, useState } from 'react'
import { describe as describeError, unwrap } from '../lib/api/errors'
import { confirmFieldConversion, previewFieldConversion, updateField } from '../lib/api/generated'
import { useHideSuggestion } from '../lib/api/suggestions'
import {
  type FindingView,
  healthKeys,
  type TableHealth,
  useHealthActions,
} from '../lib/api/tableHealth'
import { fill, useI18n } from '../lib/i18n'
import { useKeptFocus } from '../lib/useKeptFocus'
import { type SuggestionMessages, useSuggestionText } from '../locales/suggestions'
import { FieldConversion, type FieldConversionSpec } from './FieldConversion'
import { fieldTypeLabel } from './field-modal/fieldTypeCatalog'
import { Modal } from './Modal'
import { describeSuggestion } from './tableHealthSuggestions'
import { describeFinding } from './tableHealthText'
import { Button } from './ui'

const RelationFinding = lazy(() => import('./RelationFinding'))
const AutomationSuggestion = lazy(() => import('./automationsSuggestion'))
const PageSuggestion = lazy(() => import('./PageSuggestion'))

const keyOf = (f: FindingView) => `${f.kind}/${(f.fields ?? []).map((x) => x.id).join(',')}`

export default function SuggestionsTab({
  baseId,
  tables,
}: {
  baseId: string
  tables: readonly TableHealth[]
}) {
  const s = useSuggestionText()
  const [showHidden, setShowHidden] = useState(false)
  const hide = useHideSuggestion(baseId)
  // What an action did, for a screen reader: the item it was about is gone.
  const [said, setSaid] = useState('')
  const keep = useKeptFocus('[data-suggestions] > li')
  const groups = tables
    .map((table) => ({
      table,
      findings: (table.findings ?? []).filter((f) => f.suggestion && (showHidden || !f.dismissed)),
    }))
    .filter((g) => g.findings.length > 0)
  const anyHidden = tables.some((t) => (t.findings ?? []).some((f) => f.suggestion && f.dismissed))

  return (
    <div ref={keep} tabIndex={-1}>
      <p role="status" className="sr-only">
        {said}
      </p>
      <p className="mb-3 text-xs text-[var(--db-text-muted)]">{s.intro}</p>
      {hide.error ? (
        <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
          {describeError(hide.error)}
        </p>
      ) : null}
      {groups.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{s.none}</p>
      ) : (
        groups.map(({ table, findings }) => (
          // No landmark of its own: two tables may have the same name.
          <div key={table.tableId} className="mb-4">
            <h3 className="mb-1.5 text-sm font-semibold">
              <Link
                to="/bases/$baseId/tables/$tableId"
                params={{ baseId, tableId: table.tableId }}
                className="hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              >
                {table.name}
              </Link>
            </h3>
            <ul data-suggestions className="space-y-1.5">
              {findings.map((f) => (
                <Suggestion
                  key={keyOf(f)}
                  finding={f}
                  baseId={baseId}
                  table={table}
                  pending={hide.isPending}
                  onSaid={setSaid}
                  onHide={(how, about) => {
                    if (hide.isPending) return
                    setSaid('')
                    hide.mutate(
                      {
                        tableId: table.tableId,
                        kind: f.kind,
                        fieldIds: (f.fields ?? []).map((x) => x.id),
                        how,
                      },
                      {
                        onSuccess: () =>
                          setSaid(fill(how === 'restore' ? s.saidShown : s.saidHidden, { about })),
                      },
                    )
                  }}
                />
              ))}
            </ul>
          </div>
        ))
      )}
      {anyHidden ? (
        <label className="mt-2 flex items-center gap-2 text-xs text-[var(--db-text-muted)]">
          <input
            type="checkbox"
            checked={showHidden}
            onChange={(e) => setShowHidden(e.target.checked)}
          />
          {s.showHidden}
        </label>
      ) : null}
    </div>
  )
}

type How = 'later' | 'never' | 'restore'

function Suggestion({
  finding,
  baseId,
  table,
  pending,
  onHide,
  onSaid,
}: {
  finding: FindingView
  baseId: string
  table: TableHealth
  pending: boolean
  onHide: (how: How, about: string) => void
  onSaid: (text: string) => void
}) {
  const { t, locale } = useI18n()
  const s = useSuggestionText()
  // A page is about the whole table, not about one of its fields.
  const page = finding.kind.startsWith('page.')
  const field = page ? undefined : finding.fields?.[0]
  const text = describeSuggestion(finding, t, locale) ?? describeFinding(finding, t, locale)
  // What a screen reader hears, so that two buttons of a kind can be told apart.
  const about = [table.name, field?.name].filter(Boolean).join(', ')
  const named = (action: string) => `${action} (${about})`
  const hidden = finding.dismissed
  const until = finding.snoozedUntil

  const hideButtons = hidden ? (
    <>
      <span className="self-center text-xs text-[var(--db-text-muted)]">
        {until
          ? fill(s.hiddenUntil, { date: new Date(until).toLocaleDateString(locale) })
          : s.hiddenForGood}
      </span>
      <Button
        variant="quiet"
        aria-disabled={pending || undefined}
        aria-label={named(s.restore)}
        onClick={() => onHide('restore', about)}
      >
        {s.restore}
      </Button>
    </>
  ) : (
    <>
      <Button
        variant="quiet"
        aria-disabled={pending || undefined}
        aria-label={named(s.notNow)}
        onClick={() => onHide('later', about)}
      >
        {s.notNow}
      </Button>
      <Button
        variant="quiet"
        aria-disabled={pending || undefined}
        aria-label={named(field ? s.never : s.neverAtAll)}
        onClick={() => onHide('never', about)}
      >
        {field ? s.never : s.neverAtAll}
      </Button>
    </>
  )

  if (finding.kind.startsWith('links.') && finding.kind !== 'links.hierarchy_candidate') {
    return (
      <Suspense fallback={null}>
        <RelationFinding
          finding={finding}
          canAct={!hidden}
          pending={pending}
          actions={hideButtons}
        />
      </Suspense>
    )
  }
  if (finding.kind.startsWith('automation.candidate.')) {
    return (
      <Suspense fallback={null}>
        <AutomationSuggestion
          finding={finding}
          baseId={baseId}
          tableId={table.tableId}
          pending={pending}
          actions={hideButtons}
        />
      </Suspense>
    )
  }
  return (
    <li
      className={`rounded-lg border border-[var(--db-border-subtle)] bg-[var(--db-surface)] px-3 py-2 text-sm ${
        hidden ? 'opacity-70' : ''
      }`}
    >
      <p className="font-medium">
        {text.title}
        {field ? (
          <span className="font-normal text-[var(--db-text-muted)]"> · {field.name}</span>
        ) : null}
      </p>
      {text.body ? <p className="mt-0.5">{text.body}</p> : null}
      {text.points.length > 0 ? (
        <ul className="mt-1 list-disc space-y-0.5 pl-5">
          {text.points.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      ) : null}
      <Apply
        finding={finding}
        baseId={baseId}
        table={table}
        disabled={pending}
        named={named}
        onDone={() => onSaid(fill(s.saidApplied, { about }))}
      >
        {hideButtons}
      </Apply>
    </li>
  )
}

/** What a suggestion changes and the button that does it, or where to do it. */
function Apply({
  finding,
  baseId,
  table,
  disabled,
  named,
  onDone,
  children,
}: {
  finding: FindingView
  baseId: string
  table: TableHealth
  disabled: boolean
  named: (action: string) => string
  onDone: () => void
  children: ReactNode
}) {
  const s = useSuggestionText()
  const queryClient = useQueryClient()
  const { apply } = useHealthActions(baseId)
  const field = finding.fields?.[0]
  const [review, setReview] = useState(false)
  const mark = useMutation({
    mutationFn: (fieldId: string) =>
      unwrap(updateField({ path: { fieldId }, body: { personalData: true } })),
    onSuccess: () => {
      onDone()
      return queryClient.invalidateQueries()
    },
  })
  const open = !finding.dismissed
  const error = apply.error ?? mark.error
  const about = previewText(finding.kind, s)

  let button: ReactNode = null
  if (finding.kind.startsWith('page.')) {
    button = (
      <Suspense fallback={null}>
        <PageSuggestion
          baseId={baseId}
          template={finding.kind.slice('page.'.length)}
          text={s.apply}
          label={named(s.apply)}
          disabled={disabled}
        />
      </Suspense>
    )
  } else if (finding.kind === 'field.type_candidate' && field) {
    button = (
      <Button aria-label={named(s.preview)} disabled={disabled} onClick={() => setReview(true)}>
        {s.preview}
      </Button>
    )
  } else if (finding.action) {
    button = (
      <Button
        aria-label={named(s.apply)}
        aria-disabled={disabled || apply.isPending || undefined}
        onClick={() => {
          if (disabled || apply.isPending) return
          // Not a callback of mutate: what was applied may be gone by then.
          apply
            .mutateAsync({
              tableId: table.tableId,
              kind: finding.kind,
              fieldIds: (finding.fields ?? []).map((x) => x.id),
            })
            // A refusal is shown from apply.error.
            .then(onDone, () => {})
        }}
      >
        {s.apply}
      </Button>
    )
  } else if (finding.kind === 'personal.candidate' && field) {
    button = (
      <Button
        aria-label={named(s.apply)}
        aria-disabled={disabled || mark.isPending || undefined}
        onClick={() => {
          if (!disabled && !mark.isPending) mark.mutate(field.id)
        }}
      >
        {s.apply}
      </Button>
    )
  } else {
    button = (
      <Link
        to="/bases/$baseId/tables/$tableId"
        params={{ baseId, tableId: table.tableId }}
        aria-label={named(s.openTable)}
        className="inline-flex items-center rounded-md border border-[var(--db-border)] px-3 py-1.5 text-sm font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
      >
        {s.openTable}
      </Link>
    )
  }
  return (
    <>
      {open && about ? <p className="mt-1 text-[var(--db-text-muted)]">{about}</p> : null}
      {error ? (
        <p role="alert" className="mt-1 text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      <div className="mt-2 flex flex-wrap gap-2">
        {open ? button : null}
        {children}
      </div>
      {review && field ? (
        <TypeDialog
          baseId={baseId}
          field={field}
          evidence={finding.evidence as unknown as FieldConversionSpec}
          onClose={() => setReview(false)}
        />
      ) : null}
    </>
  )
}

function previewText(kind: string, s: SuggestionMessages): string {
  const words: Record<string, string> = {
    'links.hierarchy_candidate': s.previewHierarchy,
    'personal.candidate': s.previewPersonal,
    'embedding.candidate': s.previewEmbedding,
    'table.timeseries_candidate': s.previewTimeSeries,
  }
  if (kind.startsWith('page.')) return s.previewPage
  return words[kind] ?? ''
}

/** The field conversion of a suggested type: preview, then confirm. */
function TypeDialog({
  baseId,
  field,
  evidence,
  onClose,
}: {
  baseId: string
  field: { id: string; name: string }
  evidence: FieldConversionSpec
  onClose: () => void
}) {
  const { t } = useI18n()
  const s = useSuggestionText()
  const queryClient = useQueryClient()
  const { type, options } = evidence
  const initial = useMemo(() => ({ type, options }), [type, options])
  const actions = useMemo(
    () => ({
      preview: (spec: FieldConversionSpec) =>
        unwrap(previewFieldConversion({ path: { fieldId: field.id }, body: spec })),
      confirm: async (spec: FieldConversionSpec, token: string) => {
        await unwrap(
          confirmFieldConversion({ path: { fieldId: field.id }, body: { ...spec, token } }),
        )
        void queryClient.invalidateQueries()
        void queryClient.invalidateQueries({ queryKey: healthKeys.base(baseId) })
        onClose()
      },
    }),
    [field.id, baseId, queryClient, onClose],
  )
  return (
    <Modal
      open
      onClose={onClose}
      title={fill(s.typeDialogTitle, { field: field.name })}
      closeLabel={s.relationClose}
      maxWidthClass="max-w-lg"
    >
      <FieldConversion
        targets={[type]}
        typeLabel={(id) => fieldTypeLabel(id, t)}
        actions={actions}
        onBack={onClose}
        initial={initial}
      />
    </Modal>
  )
}
