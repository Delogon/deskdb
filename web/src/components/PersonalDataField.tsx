import { useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import {
  type PersonalHandlingChoice,
  useChangeFieldPersonal,
  usePersonalFieldState,
  usePersonalImpact,
} from '../lib/api/personalData'
import { fill, plural, useI18n } from '../lib/i18n'
import { PersonalHandling, REDUCIBLE_TYPES } from './PersonalHandling'

const COMPUTED = new Set(['formula', 'lookup', 'rollup', 'link'])

const action =
  'rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

/**
 * The personal data control in the settings of a field: mark it, say how many
 * members stop seeing it first, and for a computed field that reads personal
 * data, mark the result "not personal data" on purpose after a confirmation
 * that says what it reveals. Each action is saved at once, apart from the
 * field's other settings; the server allows it to those who may change the
 * schema (the exception to owners and admins) and says so otherwise.
 */
export function PersonalDataField({ fieldId, tableId }: { fieldId: string; tableId: string }) {
  const { t, locale } = useI18n()
  const state = usePersonalFieldState(fieldId, tableId)
  const baseId = state.data?.baseId
  const impact = usePersonalImpact(baseId)
  const change = useChangeFieldPersonal(fieldId)
  const [confirming, setConfirming] = useState(false)
  const field = state.data?.field
  if (!field) return null
  const computed = COMPUTED.has(field.type)
  const members = impact.data?.membersWithout ?? 0
  const run = (
    body:
      | { personalData: boolean }
      | { notPersonal: boolean }
      | { personalHandling: PersonalHandlingChoice },
  ) => change.mutate(body, { onSuccess: () => setConfirming(false) })

  return (
    <section
      aria-label={t.personalFieldHeading}
      className="space-y-2 rounded-lg border border-[var(--db-border-subtle)] p-3 text-sm"
    >
      <h3 className="font-medium">{t.personalFieldHeading}</h3>
      {field.personalData ? (
        <>
          <p>{t.personalFieldMarked}</p>
          {REDUCIBLE_TYPES.has(field.type) ? (
            <PersonalHandling
              fieldId={field.id}
              baseId={baseId}
              value={field.personalHandling ?? 'hidden'}
              disabled={change.isPending}
              onChange={(choice) => run({ personalHandling: choice })}
            />
          ) : null}
          <button
            type="button"
            className={action}
            disabled={change.isPending}
            onClick={() => run({ personalData: false })}
          >
            {t.personalFieldUnmark}
          </button>
        </>
      ) : (
        <>
          {field.personal && !field.notPersonal ? <p>{t.personalFieldInherited}</p> : null}
          {field.notPersonal ? <p>{t.personalFieldExemptState}</p> : null}
          {!field.personal || field.notPersonal ? (
            <p className="text-[var(--db-text-muted)]">
              {members > 0
                ? plural(locale, members, {
                    one: t.personalFieldImpactOne,
                    other: fill(t.personalFieldImpactMany, { count: members }),
                  })
                : t.personalFieldImpactNone}
            </p>
          ) : null}
          {!field.personal || field.notPersonal ? (
            <button
              type="button"
              className={action}
              disabled={change.isPending}
              onClick={() => run({ personalData: true })}
            >
              {t.personalFieldMark}
            </button>
          ) : null}
        </>
      )}
      {computed && !field.personalData && (field.personal || field.notPersonal) ? (
        field.notPersonal ? (
          <button
            type="button"
            className={action}
            disabled={change.isPending}
            onClick={() => run({ notPersonal: false })}
          >
            {t.personalFieldFollow}
          </button>
        ) : confirming ? (
          <div role="alertdialog" aria-label={t.personalFieldExemptTitle} className="space-y-2">
            <p>{t.personalFieldExemptWarning}</p>
            <div className="flex gap-2">
              <button
                type="button"
                className={action}
                disabled={change.isPending}
                onClick={() => run({ notPersonal: true })}
              >
                {t.personalFieldExemptConfirm}
              </button>
              <button type="button" className={action} onClick={() => setConfirming(false)}>
                {t.cancel}
              </button>
            </div>
          </div>
        ) : (
          <button type="button" className={action} onClick={() => setConfirming(true)}>
            {t.personalFieldExempt}
          </button>
        )
      ) : null}
      {change.error ? (
        <p role="alert" className="text-[var(--db-danger)]">
          {describeError(change.error)}
        </p>
      ) : null}
    </section>
  )
}
