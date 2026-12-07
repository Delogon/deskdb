import type { AutomationValue } from '../../lib/api/automations'
import { insertRef, type RefOption } from '../../lib/automationRefs'
import { fill, useI18n } from '../../lib/i18n'
import { smallInput } from './shared'

export type ValueMode = 'fixed' | 'ref' | 'template'

export function modeOf(v: AutomationValue): ValueMode {
  if (v.ref !== undefined && v.ref !== '') return 'ref'
  if (v.template !== undefined) return 'template'
  return 'fixed'
}

/** A fixed value as the field takes it: a number for a number field. */
export function fixedValue(text: string, fieldType: string | undefined): unknown {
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

export function shownValue(v: unknown): string {
  if (v === undefined || v === null) return ''
  return typeof v === 'string' ? v : JSON.stringify(v)
}

/**
 * One value of a step: a fixed value, a reference to the trigger or an
 * earlier step, or text with references in double braces.
 */
export function ValueEditor({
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

export function RefSelect({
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

export function TemplateInput({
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
