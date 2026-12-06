import { type GridUser, getSelectOptions } from '@deskdb/grid'
import { useState } from 'react'
import { askForFilter, type FilterSuggestion } from '../lib/api/aiSuggest'
import type { Field, Filter } from '../lib/api/generated'
import { useI18n } from '../lib/i18n'
import { AiPromptBox } from './AiPromptBox'

const chip =
  'inline-flex items-center rounded-full border border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-2 py-0.5 text-xs'
const button =
  'rounded px-2 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

interface AiFilterSuggestProps {
  tableId?: string
  fields: readonly Field[]
  users?: readonly GridUser[]
  operatorLabel: (operator: string) => string
  /** Called only when the person confirms the suggestion. */
  onApply: (filter: Filter) => void
}

/** "Describe what you want to see": a sentence becomes a filter to review. */
export function AiFilterSuggest({
  tableId,
  fields,
  users,
  operatorLabel,
  onApply,
}: AiFilterSuggestProps) {
  const { t } = useI18n()
  const [answer, setAnswer] = useState<FilterSuggestion | null>(null)

  const valueLabel = (field: Field | undefined, value: unknown): string => {
    if (typeof value === 'boolean') return value ? t.gridBulkYes : t.gridBulkNo
    if (field && (field.type === 'singleSelect' || field.type === 'multiSelect')) {
      const option = getSelectOptions(field.options).find((item) => item.id === value)
      if (option) return option.name
    }
    if (field && ['collaborator', 'createdBy', 'lastModifiedBy'].includes(field.type)) {
      return users?.find((user) => user.id === value)?.name ?? String(value)
    }
    return String(value ?? '')
  }

  const chips = (filter: Filter): React.ReactNode => {
    if (filter.operator === 'and' || filter.operator === 'or') {
      return (
        <fieldset className="space-y-1 border-l-2 border-[var(--db-border)] pl-2">
          <legend className="text-xs text-[var(--db-text-muted)]">
            {filter.operator === 'and' ? t.gridFilterAll : t.gridFilterAny}
          </legend>
          {(filter.args ?? []).map((arg, index) => (
            // The suggestion is read-only and never reordered.
            // biome-ignore lint/suspicious/noArrayIndexKey: stable list
            <div key={index}>{chips(arg)}</div>
          ))}
        </fieldset>
      )
    }
    const field = fields.find((item) => item.id === filter.fieldId)
    const noValue = filter.operator === 'isEmpty' || filter.operator === 'isNotEmpty'
    return (
      <span className={chip}>
        {[
          field?.name ?? '',
          operatorLabel(filter.operator),
          noValue ? '' : valueLabel(field, filter.value),
        ]
          .filter(Boolean)
          .join(' ')}
      </span>
    )
  }

  return (
    <AiPromptBox
      tableId={tableId}
      feature="filter"
      label={t.aiSuggestFilterButton}
      placeholder={t.aiSuggestFilterPlaceholder}
      onAsk={async (sentence) => {
        setAnswer(null)
        if (tableId) setAnswer(await askForFilter(tableId, sentence))
      }}
    >
      {answer?.ok && answer.filter ? (
        <section
          aria-label={t.aiSuggestFilterReview}
          className="space-y-2 rounded-lg border border-[var(--db-border)] p-2"
        >
          <p className="text-xs font-medium">{t.aiSuggestFilterReview}</p>
          {chips(answer.filter)}
          {answer.explanation ? (
            <p className="text-xs text-[var(--db-text-muted)]">{answer.explanation}</p>
          ) : null}
          {answer.repaired ? (
            <p className="text-xs text-[var(--db-text-muted)]">{t.aiSuggestRepaired}</p>
          ) : null}
          <div className="flex gap-2">
            <button
              type="button"
              className={button}
              onClick={() => {
                if (answer.filter) onApply(answer.filter)
                setAnswer(null)
              }}
            >
              {t.aiSuggestApplyFilter}
            </button>
            <button type="button" className={button} onClick={() => setAnswer(null)}>
              {t.aiSuggestDiscard}
            </button>
          </div>
        </section>
      ) : null}
      {answer && !answer.ok ? (
        <section
          role="alert"
          className="space-y-1 rounded-lg border border-[var(--db-border)] p-2 text-xs"
        >
          <p>{answer.message}</p>
          {answer.suggestion ? (
            <>
              <p className="text-[var(--db-text-muted)]">{t.aiSuggestRaw}</p>
              <pre className="whitespace-pre-wrap break-words">{answer.suggestion}</pre>
            </>
          ) : null}
        </section>
      ) : null}
    </AiPromptBox>
  )
}
