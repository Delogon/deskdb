import {
  ArrowDown,
  ArrowLeft,
  ArrowUp,
  Copy,
  FlaskConical,
  History,
  KeyRound,
  Pencil,
  Plus,
  Trash2,
  X,
} from 'lucide-react'
import { type FormEvent, useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  ACTION_TYPES,
  type ActionType,
  type Automation,
  type AutomationAction,
  type AutomationHeader,
  type AutomationRun,
  type AutomationTrigger,
  type AutomationValue,
  TRIGGER_TYPES,
  type TriggerType,
  useAutomationRuns,
  useAutomations,
  useBaseFields,
  useCreateAutomation,
  useManageAutomation,
  useSampleRecords,
} from '../lib/api/automations'
import { describe as describeError } from '../lib/api/errors'
import type { Field, Filter, TableOverview } from '../lib/api/generated'
import { useWorkspaceMembers } from '../lib/api/queries'
import {
  hasLiveRecord,
  insertRef,
  type RefOption,
  referenceOptions,
  triggerTable,
} from '../lib/automationRefs'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { GridFilters } from './GridFilters'
import { Modal } from './Modal'
import { useToast } from './Toast'

const inputClass =
  'w-full min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const smallInput =
  'min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const quietButton =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const iconButton =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

export function triggerLabel(type: string, t: Messages): string {
  switch (type) {
    case 'record.created':
      return t.automationTriggerRecordCreated
    case 'record.updated':
      return t.automationTriggerRecordUpdated
    case 'record.deleted':
      return t.automationTriggerRecordDeleted
    case 'form.submitted':
      return t.automationTriggerFormSubmitted
    case 'schedule':
      return t.automationTriggerSchedule
    case 'webhook.received':
      return t.automationTriggerWebhook
    default:
      return type
  }
}

export function actionLabel(type: string, t: Messages): string {
  switch (type) {
    case 'record.create':
      return t.automationActionRecordCreate
    case 'record.update':
      return t.automationActionRecordUpdate
    case 'record.delete':
      return t.automationActionRecordDelete
    case 'email.send':
      return t.automationActionEmail
    case 'user.notify':
      return t.automationActionNotify
    case 'url.call':
      return t.automationActionUrl
    default:
      return type
  }
}

function runStatusLabel(status: string, t: Messages): string {
  switch (status) {
    case 'queued':
      return t.automationRunQueued
    case 'running':
      return t.automationRunRunning
    case 'succeeded':
      return t.automationRunSucceeded
    case 'failed':
      return t.automationRunFailed
    case 'skipped':
      return t.automationRunSkipped
    default:
      return status
  }
}

// ------------------------------------------------------------- draft

interface Draft {
  name: string
  enabled: boolean
  trigger: AutomationTrigger
  conditions?: Filter
  actions: AutomationAction[]
  /** Keys that keep each step's controls in place when steps move. */
  keys: string[]
  loopLimit: number
}

function newKey() {
  return crypto.randomUUID()
}

function draftOf(a: Automation | null, firstTable: string | undefined): Draft {
  if (!a) {
    return {
      name: '',
      enabled: false,
      trigger: { type: 'record.created', tableId: firstTable },
      actions: [],
      keys: [],
      loopLimit: 0,
    }
  }
  const actions = structuredClone(a.actions ?? [])
  return {
    name: a.name,
    enabled: a.enabled,
    trigger: structuredClone(a.trigger),
    conditions: a.conditions ? structuredClone(a.conditions) : undefined,
    actions,
    keys: actions.map(newKey),
    loopLimit: a.loopLimit,
  }
}

function newAction(
  type: ActionType,
  firstTable: string | undefined,
  firstMember: string | undefined,
): AutomationAction {
  const to = firstMember ? [{ value: firstMember }] : []
  switch (type) {
    case 'record.create':
      return { type, tableId: firstTable, values: {} }
    case 'record.update':
      return { type, tableId: firstTable, recordId: { ref: 'trigger.record.id' }, values: {} }
    case 'record.delete':
      return { type, tableId: firstTable, recordId: { ref: 'trigger.record.id' } }
    case 'email.send':
      return { type, to, subject: { template: '' }, body: { template: '' } }
    case 'user.notify':
      return { type, to, subject: { template: '' }, body: { template: '' } }
    case 'url.call':
      return { type, method: 'POST', url: 'https://', headers: [], body: { template: '' } }
  }
}

/** A trigger as the server takes it: only the settings of its type. */
function cleanTrigger(trigger: AutomationTrigger): AutomationTrigger {
  switch (trigger.type) {
    case 'record.created':
    case 'record.deleted':
      return { type: trigger.type, tableId: trigger.tableId }
    case 'record.updated':
      return { type: trigger.type, tableId: trigger.tableId, fieldIds: trigger.fieldIds ?? [] }
    case 'form.submitted':
      return { type: trigger.type, viewId: trigger.viewId }
    case 'schedule':
      return { type: trigger.type, schedule: trigger.schedule }
    case 'webhook.received':
      return { type: trigger.type, requireSignature: trigger.requireSignature ?? false }
  }
}

function given(v: AutomationValue | undefined): boolean {
  return Boolean(v && (v.ref || v.template || (v.value !== undefined && v.value !== '')))
}

/** An action as the server takes it: empty optional values left out. */
function cleanAction(action: AutomationAction): AutomationAction {
  const out = { ...action }
  if (out.body && !given(out.body)) delete out.body
  if (out.subject && !given(out.subject)) delete out.subject
  if (out.headers) out.headers = out.headers.filter((h) => h.name.trim() !== '')
  return out
}

// ------------------------------------------------------------- modal

type Screen =
  | { kind: 'list' }
  | { kind: 'edit'; automation: Automation | null }
  | { kind: 'runs'; automation: Automation }

/**
 * The automations of a base, for the members who may manage them: a list,
 * a visual builder (trigger, conditions with the filter editor, ordered
 * steps whose values refer to the trigger and earlier steps, test runs) and
 * the run history with each step's details. docs/AUTOMATIONS.md describes
 * what runs.
 */
export function AutomationsModal({
  open,
  onClose,
  baseId,
  workspaceId,
  tables,
  focusId,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  workspaceId: string | undefined
  tables: readonly TableOverview[]
  /** An automation to open at once, as a notification link asks. */
  focusId?: string
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const automations = useAutomations(baseId, open)
  const manage = useManageAutomation(baseId)
  const [screen, setScreen] = useState<Screen>({ kind: 'list' })
  const focused = useRef<string | undefined>(undefined)

  useEffect(() => {
    if (!open || !focusId || focused.current === focusId) return
    const found = automations.data?.find((a) => a.id === focusId)
    if (found) {
      focused.current = focusId
      setScreen({ kind: 'edit', automation: found })
    }
  }, [open, focusId, automations.data])

  const close = () => {
    setScreen({ kind: 'list' })
    onClose()
  }

  const listError = manage.update.error ?? manage.remove.error ?? automations.error

  return (
    <Modal
      open={open}
      onClose={close}
      title={t.automations}
      closeLabel={t.close}
      maxWidthClass="max-w-4xl"
    >
      {screen.kind === 'edit' ? (
        <AutomationBuilder
          key={screen.automation?.id ?? 'new'}
          baseId={baseId}
          workspaceId={workspaceId}
          automation={screen.automation}
          tables={tables}
          onBack={() => setScreen({ kind: 'list' })}
          onSaved={(a) => setScreen({ kind: 'edit', automation: a })}
          onRuns={(a) => setScreen({ kind: 'runs', automation: a })}
        />
      ) : screen.kind === 'runs' ? (
        <RunHistory
          automation={screen.automation}
          onBack={() => setScreen({ kind: 'list' })}
          onEdit={() => setScreen({ kind: 'edit', automation: screen.automation })}
        />
      ) : (
        <>
          <div className="mb-3 flex items-start justify-between gap-3">
            <p className="text-sm text-[var(--db-text-muted)]">{t.automationsSubtitle}</p>
            <button
              type="button"
              className={buttonClass}
              onClick={() => setScreen({ kind: 'edit', automation: null })}
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              {t.automationNew}
            </button>
          </div>
          {listError ? (
            <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
              {describeError(listError)}
            </p>
          ) : null}
          {automations.data && automations.data.length === 0 ? (
            <p className="text-sm text-[var(--db-text-muted)]">{t.automationNone}</p>
          ) : null}
          <ul className="divide-y divide-[var(--db-border-subtle)]">
            {(automations.data ?? []).map((a) => (
              <li key={a.id} className="flex items-start justify-between gap-3 py-2.5">
                <div className="min-w-0">
                  <p className="truncate text-sm font-medium">{a.name}</p>
                  <p className="truncate text-xs text-[var(--db-text-muted)]">
                    {triggerLabel(a.trigger.type, t)} ·{' '}
                    {fill(t.automationStepCount, { n: (a.actions ?? []).length })}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <label className="mr-1 inline-flex items-center gap-1 text-xs">
                    <input
                      type="checkbox"
                      checked={a.enabled}
                      disabled={manage.update.isPending}
                      aria-label={fill(t.automationEnabledOf, { name: a.name })}
                      onChange={(e) =>
                        manage.update.mutate({
                          automationId: a.id,
                          body: { enabled: e.target.checked },
                        })
                      }
                    />
                    {t.automationEnabled}
                  </label>
                  <button
                    type="button"
                    className={iconButton}
                    aria-label={fill(t.automationRunsOf, { name: a.name })}
                    title={fill(t.automationRunsOf, { name: a.name })}
                    onClick={() => setScreen({ kind: 'runs', automation: a })}
                  >
                    <History aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className={iconButton}
                    aria-label={fill(t.automationEdit, { name: a.name })}
                    title={fill(t.automationEdit, { name: a.name })}
                    onClick={() => setScreen({ kind: 'edit', automation: a })}
                  >
                    <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className={`${iconButton} hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)]`}
                    aria-label={fill(t.automationDelete, { name: a.name })}
                    title={fill(t.automationDelete, { name: a.name })}
                    disabled={manage.remove.isPending}
                    onClick={() => {
                      if (!window.confirm(fill(t.automationDeleteConfirm, { name: a.name }))) return
                      manage.remove.mutate(a.id, {
                        onSuccess: () => notify(t.automationDeleted, 'info'),
                      })
                    }}
                  >
                    <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </Modal>
  )
}

// ------------------------------------------------------------- builder

interface BuilderContext {
  tables: readonly TableOverview[]
  fieldsOf: (tableId: string) => readonly Field[] | undefined
  members: readonly { id: string; name: string; email: string }[]
}

function AutomationBuilder({
  baseId,
  workspaceId,
  automation,
  tables,
  onBack,
  onSaved,
  onRuns,
}: {
  baseId: string
  workspaceId: string | undefined
  automation: Automation | null
  tables: readonly TableOverview[]
  onBack: () => void
  onSaved: (a: Automation) => void
  onRuns: (a: Automation) => void
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const create = useCreateAutomation(baseId)
  const manage = useManageAutomation(baseId)
  const tableIds = useMemo(() => tables.map((tb) => tb.id), [tables])
  const fields = useBaseFields(tableIds, true)
  const members = useWorkspaceMembers(workspaceId)
  const [draft, setDraft] = useState<Draft>(() => draftOf(automation, tables[0]?.id))
  const [dirty, setDirty] = useState(automation === null)
  const [addType, setAddType] = useState<ActionType>('record.create')
  const [lastRun, setLastRun] = useState<AutomationRun | null>(null)
  const nameId = useId()

  const forms = useMemo(
    () =>
      tables.flatMap((tb) =>
        (tb.views ?? [])
          .filter((v) => v.kind === 'form' && !v.personal)
          .map((v) => ({ id: v.id, name: `${tb.name} · ${v.name}`, tableId: tb.id })),
      ),
    [tables],
  )
  const formTable = (viewId: string) => forms.find((f) => f.id === viewId)?.tableId
  const ctx: BuilderContext = {
    tables,
    fieldsOf: (id) => fields[id],
    members: members.data ?? [],
  }

  const change = (next: Partial<Draft>) => {
    setDraft((d) => ({ ...d, ...next }))
    setDirty(true)
  }
  const setAction = (i: number, action: AutomationAction) =>
    change({ actions: draft.actions.map((a, j) => (j === i ? action : a)) })
  const move = (i: number, by: number) => {
    const j = i + by
    if (j < 0 || j >= draft.actions.length) return
    const actions = [...draft.actions]
    const keys = [...draft.keys]
    ;[actions[i], actions[j]] = [actions[j] as AutomationAction, actions[i] as AutomationAction]
    ;[keys[i], keys[j]] = [keys[j] as string, keys[i] as string]
    change({ actions, keys })
  }
  const removeAction = (i: number) =>
    change({
      actions: draft.actions.filter((_, j) => j !== i),
      keys: draft.keys.filter((_, j) => j !== i),
    })

  const table = triggerTable(draft.trigger, formTable)
  const pending = create.isPending || manage.update.isPending

  const save = async (): Promise<Automation | null> => {
    const trigger = cleanTrigger(draft.trigger)
    const actions = draft.actions.map(cleanAction)
    const live = hasLiveRecord(draft.trigger)
    try {
      let saved: Automation
      if (automation) {
        saved = await manage.update.mutateAsync({
          automationId: automation.id,
          body: {
            name: draft.name.trim(),
            enabled: draft.enabled,
            trigger,
            actions,
            loopLimit: draft.loopLimit,
            conditions: live && draft.conditions ? draft.conditions : { operator: 'and', args: [] },
          },
        })
      } else {
        saved = await create.mutateAsync({
          name: draft.name.trim(),
          enabled: draft.enabled,
          trigger,
          actions,
          loopLimit: draft.loopLimit,
          conditions: live ? draft.conditions : undefined,
        })
      }
      setDirty(false)
      notify(t.automationSaved)
      onSaved(saved)
      return saved
    } catch {
      return null
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save()
  }

  const runTest = async (recordId: string | undefined, body: unknown) => {
    let target = automation
    if (!target || dirty) {
      target = await save()
      if (!target) return
    }
    try {
      const run = await manage.test.mutateAsync({ automationId: target.id, recordId, body })
      setLastRun(run)
    } catch {
      // Said below the test controls.
    }
  }

  const saveError = automation ? manage.update.error : create.error

  return (
    <form onSubmit={submit} className="space-y-4" aria-labelledby={nameId}>
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" onClick={onBack} className={quietButton}>
          <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
          {t.automations}
        </button>
        <h3 id={nameId} className="min-w-0 flex-1 truncate text-sm font-semibold">
          {automation ? fill(t.automationEdit, { name: automation.name }) : t.automationNew}
        </h3>
        {automation ? (
          <button type="button" className={quietButton} onClick={() => onRuns(automation)}>
            <History aria-hidden="true" className="h-3.5 w-3.5" />
            {t.automationRuns}
          </button>
        ) : null}
      </div>

      <div className="grid gap-3 sm:grid-cols-[1fr_auto_auto] sm:items-end">
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.automationName}</span>
          <input
            required
            maxLength={200}
            value={draft.name}
            onChange={(e) => change({ name: e.target.value })}
            className={inputClass}
          />
        </label>
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.automationLoopLimit}</span>
          <input
            type="number"
            min={0}
            max={5}
            value={draft.loopLimit}
            onChange={(e) =>
              change({ loopLimit: Math.max(0, Math.min(5, Number(e.target.value))) })
            }
            className={`${inputClass} w-20`}
          />
        </label>
        <label className="inline-flex items-center gap-1.5 pb-2 text-sm">
          <input
            type="checkbox"
            checked={draft.enabled}
            onChange={(e) => change({ enabled: e.target.checked })}
          />
          {t.automationEnabled}
        </label>
      </div>

      <TriggerEditor
        trigger={draft.trigger}
        automation={automation}
        baseId={baseId}
        forms={forms}
        ctx={ctx}
        onChange={(trigger) => change({ trigger })}
      />

      {hasLiveRecord(draft.trigger) && table ? (
        <fieldset className="rounded-lg border border-[var(--db-border)] p-3">
          <legend className="px-1 text-sm font-semibold">{t.automationConditions}</legend>
          <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.automationConditionsHint}</p>
          {fields[table] ? (
            <GridFilters
              key={table}
              fields={fields[table] ?? []}
              users={ctx.members}
              filter={draft.conditions}
              onChange={(conditions) => change({ conditions })}
            />
          ) : (
            <p className="text-xs text-[var(--db-text-muted)]">{t.loading}</p>
          )}
        </fieldset>
      ) : null}

      <section aria-label={t.automationSteps} className="space-y-3">
        <h4 className="text-sm font-semibold">{t.automationSteps}</h4>
        {draft.actions.length === 0 ? (
          <p className="text-xs text-[var(--db-text-muted)]">{t.automationNoSteps}</p>
        ) : null}
        <ol className="space-y-3">
          {draft.actions.map((action, i) => (
            <li key={draft.keys[i]}>
              <ActionEditor
                index={i}
                count={draft.actions.length}
                action={action}
                refs={referenceOptions(draft.trigger, draft.actions, i, ctx.fieldsOf, t, formTable)}
                ctx={ctx}
                onChange={(a) => setAction(i, a)}
                onMove={(by) => move(i, by)}
                onRemove={() => removeAction(i)}
              />
            </li>
          ))}
        </ol>
        <div className="flex flex-wrap items-end gap-2">
          <label className="text-sm">
            <span className="mb-1 block text-xs font-medium">{t.automationStepType}</span>
            <select
              value={addType}
              onChange={(e) => setAddType(e.target.value as ActionType)}
              className={smallInput}
            >
              {ACTION_TYPES.map((type) => (
                <option key={type} value={type}>
                  {actionLabel(type, t)}
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className={quietButton}
            disabled={draft.actions.length >= 25}
            onClick={() =>
              change({
                actions: [...draft.actions, newAction(addType, tables[0]?.id, ctx.members[0]?.id)],
                keys: [...draft.keys, newKey()],
              })
            }
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            {t.automationAddStep}
          </button>
        </div>
      </section>

      {saveError ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(saveError)}
        </p>
      ) : null}
      <div className="flex flex-wrap gap-2">
        <button type="submit" disabled={pending} className={buttonClass}>
          {automation ? t.automationSave : t.automationCreate}
        </button>
        <button type="button" onClick={onBack} className={quietButton}>
          {t.cancel}
        </button>
      </div>

      <TestPanel
        trigger={draft.trigger}
        table={table}
        ctx={ctx}
        pending={manage.test.isPending || pending}
        error={manage.test.error}
        run={lastRun}
        onTest={runTest}
      />
    </form>
  )
}

// ------------------------------------------------------------- trigger

function TriggerEditor({
  trigger,
  automation,
  baseId,
  forms,
  ctx,
  onChange,
}: {
  trigger: AutomationTrigger
  automation: Automation | null
  baseId: string
  forms: { id: string; name: string }[]
  ctx: BuilderContext
  onChange: (trigger: AutomationTrigger) => void
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const manage = useManageAutomation(baseId)
  const [webhook, setWebhook] = useState(automation?.webhook)
  const fields = trigger.tableId ? (ctx.fieldsOf(trigger.tableId) ?? []) : []
  const schedule = trigger.schedule ?? { intervalMinutes: 60 }
  const usesCron = schedule.cron !== undefined

  const copy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value)
      notify(t.automationCopied)
    } catch {
      // The value stays selectable in its field.
    }
  }

  const setType = (type: TriggerType) => {
    const tableId = trigger.tableId ?? ctx.tables[0]?.id
    switch (type) {
      case 'schedule':
        onChange({ type, schedule: { intervalMinutes: 60 } })
        break
      case 'form.submitted':
        onChange({ type, viewId: forms[0]?.id })
        break
      case 'webhook.received':
        onChange({ type, requireSignature: false })
        break
      default:
        onChange({ type, tableId })
    }
  }

  return (
    <fieldset className="space-y-3 rounded-lg border border-[var(--db-border)] p-3">
      <legend className="px-1 text-sm font-semibold">{t.automationTrigger}</legend>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.automationTriggerType}</span>
          <select
            value={trigger.type}
            onChange={(e) => setType(e.target.value as TriggerType)}
            className={inputClass}
          >
            {TRIGGER_TYPES.map((type) => (
              <option key={type} value={type}>
                {triggerLabel(type, t)}
              </option>
            ))}
          </select>
        </label>
        {trigger.type.startsWith('record.') ? (
          <label className="block text-sm">
            <span className="mb-1 block font-medium">{t.automationTable}</span>
            <select
              value={trigger.tableId ?? ''}
              onChange={(e) => onChange({ ...trigger, tableId: e.target.value, fieldIds: [] })}
              className={inputClass}
            >
              {ctx.tables.map((tb) => (
                <option key={tb.id} value={tb.id}>
                  {tb.name}
                </option>
              ))}
            </select>
          </label>
        ) : null}
        {trigger.type === 'form.submitted' ? (
          <label className="block text-sm">
            <span className="mb-1 block font-medium">{t.automationForm}</span>
            <select
              value={trigger.viewId ?? ''}
              onChange={(e) => onChange({ ...trigger, viewId: e.target.value })}
              className={inputClass}
            >
              {forms.length === 0 ? <option value="">{t.automationNoForms}</option> : null}
              {forms.map((f) => (
                <option key={f.id} value={f.id}>
                  {f.name}
                </option>
              ))}
            </select>
          </label>
        ) : null}
      </div>

      {trigger.type === 'record.updated' && fields.length > 0 ? (
        <fieldset>
          <legend className="mb-1 text-xs font-medium">{t.automationWatchedFields}</legend>
          <div className="grid gap-1 sm:grid-cols-3">
            {fields.map((f) => (
              <label key={f.id} className="inline-flex items-center gap-1.5 text-xs">
                <input
                  type="checkbox"
                  checked={(trigger.fieldIds ?? []).includes(f.id)}
                  onChange={(e) => {
                    const ids = new Set(trigger.fieldIds ?? [])
                    if (e.target.checked) ids.add(f.id)
                    else ids.delete(f.id)
                    onChange({
                      ...trigger,
                      fieldIds: fields.map((x) => x.id).filter((id) => ids.has(id)),
                    })
                  }}
                />
                {f.name}
              </label>
            ))}
          </div>
        </fieldset>
      ) : null}

      {trigger.type === 'schedule' ? (
        <div className="grid gap-3 sm:grid-cols-3">
          <label className="block text-sm">
            <span className="mb-1 block font-medium">{t.automationScheduleKind}</span>
            <select
              value={usesCron ? 'cron' : 'interval'}
              onChange={(e) =>
                onChange({
                  ...trigger,
                  schedule:
                    e.target.value === 'cron'
                      ? { cron: '0 9 * * 1-5', timeZone: 'UTC' }
                      : { intervalMinutes: 60 },
                })
              }
              className={inputClass}
            >
              <option value="interval">{t.automationScheduleInterval}</option>
              <option value="cron">{t.automationScheduleCron}</option>
            </select>
          </label>
          {usesCron ? (
            <>
              <label className="block text-sm">
                <span className="mb-1 block font-medium">{t.automationCron}</span>
                <input
                  value={schedule.cron ?? ''}
                  onChange={(e) =>
                    onChange({ ...trigger, schedule: { ...schedule, cron: e.target.value } })
                  }
                  className={`${inputClass} font-mono`}
                />
              </label>
              <label className="block text-sm">
                <span className="mb-1 block font-medium">{t.automationTimeZone}</span>
                <input
                  value={schedule.timeZone ?? ''}
                  onChange={(e) =>
                    onChange({ ...trigger, schedule: { ...schedule, timeZone: e.target.value } })
                  }
                  className={inputClass}
                />
              </label>
            </>
          ) : (
            <label className="block text-sm">
              <span className="mb-1 block font-medium">{t.automationIntervalMinutes}</span>
              <input
                type="number"
                min={5}
                max={43200}
                value={schedule.intervalMinutes ?? 60}
                onChange={(e) =>
                  onChange({ ...trigger, schedule: { intervalMinutes: Number(e.target.value) } })
                }
                className={inputClass}
              />
            </label>
          )}
        </div>
      ) : null}

      {trigger.type === 'webhook.received' ? (
        <div className="space-y-2">
          <label className="inline-flex items-center gap-1.5 text-sm">
            <input
              type="checkbox"
              checked={trigger.requireSignature ?? false}
              onChange={(e) => onChange({ ...trigger, requireSignature: e.target.checked })}
            />
            {t.automationRequireSignature}
          </label>
          {automation && webhook && automation.trigger.type === 'webhook.received' ? (
            <>
              <SecretLine label={t.automationWebhookUrl} value={webhook.url} onCopy={copy} />
              <SecretLine
                label={t.automationSigningSecret}
                value={webhook.signingSecret}
                onCopy={copy}
              />
              <p className="text-xs text-[var(--db-text-muted)]">
                {fill(t.automationWebhookHint, { kb: Math.round(webhook.maxBodyBytes / 1024) })}
              </p>
              <button
                type="button"
                className={quietButton}
                disabled={manage.rotate.isPending}
                onClick={() => {
                  if (!window.confirm(t.automationRotateConfirm)) return
                  manage.rotate.mutate(automation.id, {
                    onSuccess: (a) => setWebhook(a.webhook),
                  })
                }}
              >
                <KeyRound aria-hidden="true" className="h-3.5 w-3.5" />
                {t.automationRotate}
              </button>
            </>
          ) : (
            <p className="text-xs text-[var(--db-text-muted)]">{t.automationWebhookAfterSave}</p>
          )}
        </div>
      ) : null}
    </fieldset>
  )
}

function SecretLine({
  label,
  value,
  onCopy,
}: {
  label: string
  value: string
  onCopy: (value: string) => Promise<void>
}) {
  const { t } = useI18n()
  return (
    <div className="flex items-end gap-2">
      <label className="block min-w-0 flex-1 text-sm">
        <span className="mb-1 block font-medium">{label}</span>
        <input
          readOnly
          value={value}
          onFocus={(e) => e.currentTarget.select()}
          className={`${inputClass} font-mono text-xs`}
        />
      </label>
      <button
        type="button"
        className={quietButton}
        aria-label={fill(t.automationCopy, { what: label })}
        onClick={() => void onCopy(value)}
      >
        <Copy aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

// ------------------------------------------------------------- steps

function ActionEditor({
  index,
  count,
  action,
  refs,
  ctx,
  onChange,
  onMove,
  onRemove,
}: {
  index: number
  count: number
  action: AutomationAction
  refs: RefOption[]
  ctx: BuilderContext
  onChange: (a: AutomationAction) => void
  onMove: (by: number) => void
  onRemove: () => void
}) {
  const { t } = useI18n()
  const step = fill(t.automationStep, { n: index + 1 })
  const headingId = useId()

  return (
    <section
      aria-labelledby={headingId}
      className="space-y-3 rounded-lg border border-[var(--db-border)] p-3"
    >
      <div className="flex items-center gap-2">
        <h5 id={headingId} className="min-w-0 flex-1 truncate text-sm font-semibold">
          {step}: {actionLabel(action.type, t)}
        </h5>
        <button
          type="button"
          className={iconButton}
          aria-label={fill(t.automationMoveUp, { step })}
          title={fill(t.automationMoveUp, { step })}
          disabled={index === 0}
          onClick={() => onMove(-1)}
        >
          <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          className={iconButton}
          aria-label={fill(t.automationMoveDown, { step })}
          title={fill(t.automationMoveDown, { step })}
          disabled={index === count - 1}
          onClick={() => onMove(1)}
        >
          <ArrowDown aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          className={`${iconButton} hover:text-[var(--db-danger)]`}
          aria-label={fill(t.automationRemoveStep, { step })}
          title={fill(t.automationRemoveStep, { step })}
          onClick={onRemove}
        >
          <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>

      {action.type.startsWith('record.') ? (
        <RecordActionEditor step={step} action={action} refs={refs} ctx={ctx} onChange={onChange} />
      ) : null}
      {action.type === 'email.send' || action.type === 'user.notify' ? (
        <MessageActionEditor
          step={step}
          action={action}
          refs={refs}
          ctx={ctx}
          onChange={onChange}
        />
      ) : null}
      {action.type === 'url.call' ? (
        <UrlActionEditor step={step} action={action} refs={refs} onChange={onChange} />
      ) : null}
    </section>
  )
}

function RecordActionEditor({
  step,
  action,
  refs,
  ctx,
  onChange,
}: {
  step: string
  action: AutomationAction
  refs: RefOption[]
  ctx: BuilderContext
  onChange: (a: AutomationAction) => void
}) {
  const { t } = useI18n()
  const fields = action.tableId ? (ctx.fieldsOf(action.tableId) ?? []) : []
  const writable = fields.filter((f) => !f.readOnly && f.access !== 'read_only')
  const values = action.values ?? {}
  const unmapped = writable.filter((f) => !(f.id in values))
  const [adding, setAdding] = useState('')

  return (
    <div className="space-y-3">
      <label className="block text-sm">
        <span className="mb-1 block font-medium">{t.automationTable}</span>
        <select
          aria-label={`${step}: ${t.automationTable}`}
          value={action.tableId ?? ''}
          onChange={(e) => onChange({ ...action, tableId: e.target.value, values: {} })}
          className={inputClass}
        >
          {ctx.tables.map((tb) => (
            <option key={tb.id} value={tb.id}>
              {tb.name}
            </option>
          ))}
        </select>
      </label>
      {action.type !== 'record.create' ? (
        <ValueEditor
          label={`${step}: ${t.automationRecord}`}
          value={action.recordId ?? { ref: 'trigger.record.id' }}
          refs={refs.filter((r) => r.path.endsWith('.id') || r.path.endsWith('recordId'))}
          onChange={(recordId) => onChange({ ...action, recordId })}
        />
      ) : null}
      {action.type !== 'record.delete' ? (
        <fieldset className="space-y-2">
          <legend className="mb-1 text-xs font-medium">{t.automationValues}</legend>
          {Object.entries(values).map(([fieldId, value]) => {
            const field = fields.find((f) => f.id === fieldId)
            const name = field?.name ?? fieldId
            return (
              <div key={fieldId} className="flex items-start gap-2">
                <div className="min-w-0 flex-1">
                  <ValueEditor
                    label={`${step}: ${name}`}
                    value={value}
                    refs={refs}
                    fieldType={field?.type}
                    onChange={(v) => onChange({ ...action, values: { ...values, [fieldId]: v } })}
                  />
                </div>
                <button
                  type="button"
                  className={iconButton}
                  aria-label={fill(t.automationRemoveValue, { field: name })}
                  title={fill(t.automationRemoveValue, { field: name })}
                  onClick={() => {
                    const next = { ...values }
                    delete next[fieldId]
                    onChange({ ...action, values: next })
                  }}
                >
                  <X aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
          {unmapped.length > 0 ? (
            <div className="flex items-center gap-2">
              <select
                aria-label={`${step}: ${t.automationAddValue}`}
                value={adding}
                onChange={(e) => setAdding(e.target.value)}
                className={smallInput}
              >
                <option value="">{t.automationChooseField}</option>
                {unmapped.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.name}
                  </option>
                ))}
              </select>
              <button
                type="button"
                className={quietButton}
                disabled={!adding}
                onClick={() => {
                  onChange({ ...action, values: { ...values, [adding]: { template: '' } } })
                  setAdding('')
                }}
              >
                <Plus aria-hidden="true" className="h-3.5 w-3.5" />
                {t.automationAddValue}
              </button>
            </div>
          ) : null}
        </fieldset>
      ) : null}
    </div>
  )
}

function MessageActionEditor({
  step,
  action,
  refs,
  ctx,
  onChange,
}: {
  step: string
  action: AutomationAction
  refs: RefOption[]
  ctx: BuilderContext
  onChange: (a: AutomationAction) => void
}) {
  const { t } = useI18n()
  const email = action.type === 'email.send'
  const to = action.to ?? []
  return (
    <div className="space-y-3">
      <RecipientsEditor
        step={step}
        to={to}
        refs={refs}
        members={ctx.members}
        addresses={email}
        onChange={(next) => onChange({ ...action, to: next })}
      />
      <ValueEditor
        label={`${step}: ${email ? t.automationSubject : t.automationTitle}`}
        value={action.subject ?? { template: '' }}
        refs={refs}
        onChange={(subject) => onChange({ ...action, subject })}
      />
      <ValueEditor
        label={`${step}: ${email ? t.automationEmailBody : t.automationMessage}`}
        value={action.body ?? { template: '' }}
        refs={refs}
        multiline
        onChange={(body) => onChange({ ...action, body })}
      />
    </div>
  )
}

type RecipientKind = 'member' | 'address' | 'ref'

function recipientKind(v: AutomationValue): RecipientKind {
  if (v.ref || v.template) return 'ref'
  return typeof v.value === 'string' && v.value.includes('@') ? 'address' : 'member'
}

function RecipientsEditor({
  step,
  to,
  refs,
  members,
  addresses,
  onChange,
}: {
  step: string
  to: AutomationValue[]
  refs: RefOption[]
  members: BuilderContext['members']
  addresses: boolean
  onChange: (to: AutomationValue[]) => void
}) {
  const { t } = useI18n()
  const set = (i: number, v: AutomationValue) => onChange(to.map((x, j) => (j === i ? v : x)))
  return (
    <fieldset className="space-y-2">
      <legend className="mb-1 text-xs font-medium">{t.automationRecipients}</legend>
      {to.map((v, i) => {
        const kind = recipientKind(v)
        const label = fill(t.automationRecipientN, { step, n: i + 1 })
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: recipients have no identity of their own
          <div key={i} className="flex flex-wrap items-center gap-2">
            <select
              aria-label={`${label}: ${t.automationRecipientKind}`}
              value={kind}
              onChange={(e) => {
                const next = e.target.value as RecipientKind
                set(
                  i,
                  next === 'ref'
                    ? { ref: refs[0]?.path ?? '' }
                    : next === 'member'
                      ? { value: members[0]?.id ?? '' }
                      : { value: '' },
                )
              }}
              className={smallInput}
            >
              <option value="member">{t.automationRecipientMember}</option>
              {addresses ? <option value="address">{t.automationRecipientAddress}</option> : null}
              <option value="ref">{t.automationRecipientField}</option>
            </select>
            {kind === 'member' ? (
              <select
                aria-label={label}
                value={String(v.value ?? '')}
                onChange={(e) => set(i, { value: e.target.value })}
                className={`${smallInput} flex-1`}
              >
                {v.value ? null : <option value="">{t.automationChooseMember}</option>}
                {members.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name} ({m.email})
                  </option>
                ))}
              </select>
            ) : kind === 'address' ? (
              <input
                type="email"
                aria-label={label}
                value={String(v.value ?? '')}
                placeholder="name@example.com"
                onChange={(e) => set(i, { value: e.target.value })}
                className={`${smallInput} flex-1`}
              />
            ) : (
              <RefSelect
                label={label}
                value={v.ref ?? ''}
                refs={refs}
                onChange={(ref) => set(i, { ref })}
              />
            )}
            <button
              type="button"
              className={iconButton}
              aria-label={fill(t.automationRemoveRecipient, { recipient: label })}
              title={fill(t.automationRemoveRecipient, { recipient: label })}
              onClick={() => onChange(to.filter((_, j) => j !== i))}
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          </div>
        )
      })}
      <button
        type="button"
        className={quietButton}
        disabled={to.length >= 50}
        onClick={() => onChange([...to, { value: members[0]?.id ?? '' }])}
      >
        <Plus aria-hidden="true" className="h-3.5 w-3.5" />
        {t.automationAddRecipient}
      </button>
    </fieldset>
  )
}

function UrlActionEditor({
  step,
  action,
  refs,
  onChange,
}: {
  step: string
  action: AutomationAction
  refs: RefOption[]
  onChange: (a: AutomationAction) => void
}) {
  const { t } = useI18n()
  const headers = action.headers ?? []
  const setHeader = (i: number, h: AutomationHeader) =>
    onChange({ ...action, headers: headers.map((x, j) => (j === i ? h : x)) })
  return (
    <div className="space-y-3">
      <div className="grid gap-3 sm:grid-cols-[auto_1fr]">
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.automationMethod}</span>
          <select
            aria-label={`${step}: ${t.automationMethod}`}
            value={action.method ?? 'POST'}
            onChange={(e) =>
              onChange({ ...action, method: e.target.value as AutomationAction['method'] })
            }
            className={inputClass}
          >
            {['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </label>
        <TemplateInput
          label={`${step}: ${t.automationUrl}`}
          shownLabel={t.automationUrl}
          value={action.url ?? ''}
          refs={refs}
          mono
          onChange={(url) => onChange({ ...action, url })}
        />
      </div>
      <p className="text-xs text-[var(--db-text-muted)]">{t.automationUrlHint}</p>
      <fieldset className="space-y-2">
        <legend className="mb-1 text-xs font-medium">{t.automationHeaders}</legend>
        {headers.map((h, i) => {
          const label = fill(t.automationHeaderN, { step, n: i + 1 })
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: headers are edited in place
            <div key={i} className="flex flex-wrap items-center gap-2">
              <input
                aria-label={`${label}: ${t.automationHeaderName}`}
                placeholder={t.automationHeaderName}
                value={h.name}
                onChange={(e) => setHeader(i, { ...h, name: e.target.value })}
                className={`${smallInput} w-40 font-mono`}
              />
              <input
                aria-label={`${label}: ${t.automationHeaderValue}`}
                type={h.secret ? 'password' : 'text'}
                autoComplete="off"
                placeholder={
                  h.secret && h.secretId ? t.automationSecretKept : t.automationHeaderValue
                }
                value={h.value ?? ''}
                onChange={(e) => setHeader(i, { ...h, value: e.target.value })}
                className={`${smallInput} flex-1 font-mono`}
              />
              <label className="inline-flex items-center gap-1 text-xs">
                <input
                  type="checkbox"
                  checked={h.secret ?? false}
                  onChange={(e) =>
                    setHeader(i, { ...h, secret: e.target.checked, secretId: undefined, value: '' })
                  }
                />
                {t.automationHeaderSecret}
              </label>
              <button
                type="button"
                className={iconButton}
                aria-label={fill(t.automationRemoveHeader, { header: label })}
                title={fill(t.automationRemoveHeader, { header: label })}
                onClick={() => onChange({ ...action, headers: headers.filter((_, j) => j !== i) })}
              >
                <X aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            </div>
          )
        })}
        <button
          type="button"
          className={quietButton}
          disabled={headers.length >= 20}
          onClick={() => onChange({ ...action, headers: [...headers, { name: '', value: '' }] })}
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          {t.automationAddHeader}
        </button>
      </fieldset>
      {action.method !== 'GET' ? (
        <ValueEditor
          label={`${step}: ${t.automationRequestBody}`}
          value={action.body ?? { template: '' }}
          refs={refs}
          multiline
          onChange={(body) => onChange({ ...action, body })}
        />
      ) : null}
    </div>
  )
}

// ------------------------------------------------------------- values

type ValueMode = 'fixed' | 'ref' | 'template'

function modeOf(v: AutomationValue): ValueMode {
  if (v.ref !== undefined && v.ref !== '') return 'ref'
  if (v.template !== undefined) return 'template'
  return 'fixed'
}

/** A fixed value as the field takes it: a number for a number field. */
function fixedValue(text: string, fieldType: string | undefined): unknown {
  if (
    fieldType === 'number' ||
    fieldType === 'currency' ||
    fieldType === 'percent' ||
    fieldType === 'rating'
  ) {
    return text.trim() === '' ? null : Number(text)
  }
  if (fieldType === 'checkbox') return text === 'true'
  return text
}

function shownValue(v: unknown): string {
  if (v === undefined || v === null) return ''
  return typeof v === 'string' ? v : JSON.stringify(v)
}

/**
 * One value of a step: a fixed value, a reference to the trigger or an
 * earlier step, or text with references in double braces.
 */
function ValueEditor({
  label,
  value,
  refs,
  fieldType,
  multiline,
  onChange,
}: {
  label: string
  value: AutomationValue
  refs: RefOption[]
  fieldType?: string
  multiline?: boolean
  onChange: (v: AutomationValue) => void
}) {
  const { t } = useI18n()
  const mode = modeOf(value)
  return (
    <div className="space-y-1">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-xs font-medium">{label}</span>
        <select
          aria-label={fill(t.automationValueMode, { value: label })}
          value={mode}
          onChange={(e) => {
            const next = e.target.value as ValueMode
            onChange(
              next === 'ref'
                ? { ref: refs[0]?.path ?? '' }
                : next === 'template'
                  ? { template: '' }
                  : { value: fixedValue('', fieldType) },
            )
          }}
          className={smallInput}
        >
          <option value="template">{t.automationModeTemplate}</option>
          <option value="ref">{t.automationModeRef}</option>
          <option value="fixed">{t.automationModeFixed}</option>
        </select>
      </div>
      {mode === 'ref' ? (
        <RefSelect
          label={label}
          value={value.ref ?? ''}
          refs={refs}
          onChange={(ref) => onChange({ ref })}
        />
      ) : mode === 'template' ? (
        <TemplateInput
          label={label}
          value={value.template ?? ''}
          refs={refs}
          multiline={multiline}
          onChange={(template) => onChange({ template })}
        />
      ) : fieldType === 'checkbox' ? (
        <select
          aria-label={label}
          value={value.value === true ? 'true' : 'false'}
          onChange={(e) => onChange({ value: e.target.value === 'true' })}
          className={smallInput}
        >
          <option value="true">{t.automationYes}</option>
          <option value="false">{t.automationNo}</option>
        </select>
      ) : (
        <input
          aria-label={label}
          type={fieldType === 'number' ? 'number' : 'text'}
          value={shownValue(value.value)}
          onChange={(e) => onChange({ value: fixedValue(e.target.value, fieldType) })}
          className={`${smallInput} w-full`}
        />
      )}
    </div>
  )
}

function RefSelect({
  label,
  value,
  refs,
  onChange,
}: {
  label: string
  value: string
  refs: RefOption[]
  onChange: (ref: string) => void
}) {
  const { t } = useI18n()
  const known = refs.some((r) => r.path === value)
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      className={`${smallInput} w-full`}
    >
      {!known ? <option value={value}>{value || t.automationChooseRef}</option> : null}
      {refs.map((r) => (
        <option key={r.path} value={r.path}>
          {r.label}
        </option>
      ))}
    </select>
  )
}

function TemplateInput({
  label,
  shownLabel,
  value,
  refs,
  multiline,
  mono,
  onChange,
}: {
  label: string
  shownLabel?: string
  value: string
  refs: RefOption[]
  multiline?: boolean
  mono?: boolean
  onChange: (text: string) => void
}) {
  const { t } = useI18n()
  const className = `${smallInput} w-full ${mono ? 'font-mono' : ''}`
  return (
    <div className="space-y-1">
      {shownLabel ? <span className="block text-sm font-medium">{shownLabel}</span> : null}
      {multiline ? (
        <textarea
          aria-label={label}
          rows={3}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className={className}
        />
      ) : (
        <input
          aria-label={label}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className={className}
        />
      )}
      {refs.length > 0 ? (
        <select
          aria-label={fill(t.automationInsertRef, { value: label })}
          value=""
          onChange={(e) => {
            if (e.target.value) onChange(insertRef(value, e.target.value))
          }}
          className={smallInput}
        >
          <option value="">{t.automationInsertRefShort}</option>
          {refs.map((r) => (
            <option key={r.path} value={r.path}>
              {r.label}
            </option>
          ))}
        </select>
      ) : null}
    </div>
  )
}

// ------------------------------------------------------------- tests and runs

function TestPanel({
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
          <RunDetail run={run} />
        </div>
      ) : null}
    </section>
  )
}

function RunHistory({
  automation,
  onBack,
  onEdit,
}: {
  automation: Automation
  onBack: () => void
  onEdit: () => void
}) {
  const { t, locale } = useI18n()
  const runs = useAutomationRuns(automation.id)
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
                </span>
              </span>
              <span className="shrink-0 text-xs text-[var(--db-text-muted)]">
                {fill(t.automationStepCount, { n: r.steps?.length ?? 0 })}
                {r.durationMs != null ? ` · ${r.durationMs} ms` : ''}
              </span>
            </button>
            {openId === r.id ? <RunDetail run={r} /> : null}
          </li>
        ))}
      </ul>
    </section>
  )
}

function RunDetail({ run }: { run: AutomationRun }) {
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
