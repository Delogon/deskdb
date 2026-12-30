import { Copy, KeyRound } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import {
  type Automation,
  type AutomationTrigger,
  TRIGGER_TYPES,
  type TriggerType,
  useManageAutomation,
} from '../../lib/api/automations'
import { fill, useI18n } from '../../lib/i18n'
import { useCopy } from '../../lib/useCopy'
import type { BuilderContext } from './AutomationBuilder'
import { inputClass, quietButton, triggerLabel } from './shared'

const DueNote = lazy(() => import('../automationsSuggestion').then((m) => ({ default: m.DueNote })))

export function TriggerEditor({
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
  const manage = useManageAutomation(baseId)
  const [webhook, setWebhook] = useState(automation?.webhook)
  const fields = trigger.tableId ? (ctx.fieldsOf(trigger.tableId) ?? []) : []
  const schedule = trigger.schedule ?? { intervalMinutes: 60 }
  const usesCron = schedule.cron !== undefined

  // Without a clipboard the value stays selectable in its field.
  const copyText = useCopy()
  const copy = (value: string) => copyText(value, t.automationCopied)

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
        {trigger.type === 'button.pressed' ? (
          <label className="block text-sm">
            <span className="mb-1 block font-medium">{t.automationButtonTable}</span>
            <select
              value={trigger.tableId ?? ''}
              onChange={(e) => onChange({ ...trigger, tableId: e.target.value || undefined })}
              className={inputClass}
            >
              <option value="">{t.automationButtonNoRecord}</option>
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

      {trigger.type === 'button.pressed' ? (
        <p className="text-xs text-[var(--db-text-muted)]">{t.automationButtonHint}</p>
      ) : null}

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

      {trigger.type === 'schedule' && trigger.dueFieldId ? (
        <Suspense fallback={null}>
          <DueNote />
        </Suspense>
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

export function SecretLine({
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
