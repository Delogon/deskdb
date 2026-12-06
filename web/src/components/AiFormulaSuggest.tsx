import { useState } from 'react'
import { askForFormula, type FormulaSuggestion } from '../lib/api/aiSuggest'
import { useI18n } from '../lib/i18n'
import { AiPromptBox } from './AiPromptBox'

interface AiFormulaSuggestProps {
  tableId?: string
  /** The formula field being edited, when it exists. */
  fieldId?: string
  /** Puts the suggestion into the editor. Saving stays the person's step. */
  onFormula: (formula: string) => void
}

/** "Describe the calculation": a description becomes formula text in the editor. */
export function AiFormulaSuggest({ tableId, fieldId, onFormula }: AiFormulaSuggestProps) {
  const { t } = useI18n()
  const [answer, setAnswer] = useState<FormulaSuggestion | null>(null)

  return (
    <AiPromptBox
      tableId={tableId}
      feature="formula"
      label={t.aiSuggestFormulaButton}
      placeholder={t.aiSuggestFormulaPlaceholder}
      onAsk={async (description) => {
        setAnswer(null)
        if (!tableId) return
        const result = await askForFormula(tableId, description, fieldId)
        setAnswer(result)
        if (result.ok && result.formula) onFormula(result.formula)
      }}
    >
      {answer?.ok ? (
        <div className="space-y-1 text-xs">
          {answer.explanation ? <p>{answer.explanation}</p> : null}
          <p className="text-[var(--db-text-muted)]">{t.aiSuggestFormulaPlaced}</p>
          {answer.repaired ? (
            <p className="text-[var(--db-text-muted)]">{t.aiSuggestRepaired}</p>
          ) : null}
        </div>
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
