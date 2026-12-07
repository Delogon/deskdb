import { ArrowLeft, History, Plus } from 'lucide-react'
import { type FormEvent, useId, useMemo, useState } from 'react'
import {
  ACTION_TYPES,
  type ActionType,
  type Automation,
  type AutomationAction,
  type AutomationRun,
  useBaseFields,
  useCreateAutomation,
  useManageAutomation,
} from '../../lib/api/automations'
import { describe as describeError } from '../../lib/api/errors'
import type { Field, TableOverview } from '../../lib/api/generated'
import { useWorkspaceMembers } from '../../lib/api/queries'
import { hasLiveRecord, referenceOptions, triggerTable } from '../../lib/automationRefs'
import { fill, useI18n } from '../../lib/i18n'
import { GridFilters } from '../GridFilters'
import { useToast } from '../Toast'
import { cleanAction, cleanTrigger, type Draft, draftOf, newAction, newKey } from './draft'
import { TestPanel } from './Runs'
import { ActionEditor } from './StepEditors'
import { actionLabel, buttonClass, inputClass, quietButton, smallInput } from './shared'
import { TriggerEditor } from './TriggerEditor'

export interface BuilderContext {
  tables: readonly TableOverview[]
  fieldsOf: (tableId: string) => readonly Field[] | undefined
  members: readonly { id: string; name: string; email: string }[]
}

export function AutomationBuilder({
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
