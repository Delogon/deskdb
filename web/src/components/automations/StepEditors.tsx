import { ArrowDown, ArrowUp, Plus, Trash2, X } from 'lucide-react'
import { useId, useState } from 'react'
import type { AutomationAction, AutomationHeader, AutomationValue } from '../../lib/api/automations'
import type { RefOption } from '../../lib/automationRefs'
import { fill, useI18n } from '../../lib/i18n'
import type { BuilderContext } from './AutomationBuilder'
import { actionLabel, iconButton, inputClass, quietButton, smallInput } from './shared'
import { RefSelect, TemplateInput, ValueEditor } from './ValueEditor'

export function ActionEditor({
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

export function RecordActionEditor({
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

export function MessageActionEditor({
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

export type RecipientKind = 'member' | 'address' | 'ref'

export function recipientKind(v: AutomationValue): RecipientKind {
  if (v.ref || v.template) return 'ref'
  return typeof v.value === 'string' && v.value.includes('@') ? 'address' : 'member'
}

export function RecipientsEditor({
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

export function UrlActionEditor({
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
