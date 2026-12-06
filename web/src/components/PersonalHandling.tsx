import { type PersonalHandlingChoice, usePersonalDistinct } from '../lib/api/personalData'
import { fill, useI18n } from '../lib/i18n'

/** Field types that may be masked or given a pseudonym. */
export const REDUCIBLE_TYPES = new Set(['text', 'email', 'phone', 'url'])

const CHOICES: PersonalHandlingChoice[] = ['hidden', 'masked', 'pseudonym']

/**
 * What members without the permission get of a personal text-like field:
 * nothing (hidden, the default), that a value exists (masked), or a stable
 * code per value (pseudonym), each with one sentence on what it reveals. A
 * pseudonym on a field with few distinct values warns that the codes show
 * the distribution. Neither reduced form is anonymous, and the text says so.
 */
export function PersonalHandling({
  fieldId,
  baseId,
  value,
  disabled,
  onChange,
}: {
  fieldId: string
  baseId: string | undefined
  value: PersonalHandlingChoice
  disabled?: boolean
  onChange: (choice: PersonalHandlingChoice) => void
}) {
  const { t } = useI18n()
  const distinct = usePersonalDistinct(baseId, fieldId)
  const known = distinct.data?.distinctValues
  const limit = distinct.data?.distinctLimit ?? 20
  const few = known !== undefined && known < limit
  const sentence: Record<PersonalHandlingChoice, string> = {
    hidden: t.personalHandlingHidden,
    masked: t.personalHandlingMasked,
    pseudonym: t.personalHandlingPseudonym,
  }
  return (
    <fieldset className="space-y-1.5" disabled={disabled}>
      <legend className="text-xs font-medium">{t.personalHandlingHeading}</legend>
      {CHOICES.map((choice) => (
        <label key={choice} className="flex items-start gap-2 text-xs">
          <input
            type="radio"
            name={`personal-handling-${fieldId}`}
            className="mt-0.5"
            checked={value === choice}
            onChange={() => onChange(choice)}
          />
          <span>{sentence[choice]}</span>
        </label>
      ))}
      {value === 'masked' ? (
        <p className="text-xs text-[var(--db-text-muted)]">{t.personalHandlingMaskedHint}</p>
      ) : null}
      {value === 'pseudonym' ? (
        <p className="text-xs text-[var(--db-text-muted)]">{t.personalHandlingPseudonymNote}</p>
      ) : null}
      {few && value !== 'hidden' ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {fill(t.personalHandlingFewValues, { count: known })}
        </p>
      ) : null}
      {few && value === 'hidden' ? (
        <p className="text-xs text-[var(--db-text-muted)]">
          {fill(t.personalHandlingFewValues, { count: known })}
        </p>
      ) : null}
    </fieldset>
  )
}
