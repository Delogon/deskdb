import { fill } from '../../lib/i18n'
import { AiFormulaSuggest } from '../AiFormulaSuggest'
import { inputClassName, type OptionEditor, type Options } from './types'

export interface FormulaDraft {
  formula: string
}

export const formulaOptions: OptionEditor<FormulaDraft> = {
  // The server keeps field ids in a formula; the person reads and types names.
  parse: (options: Options | undefined, ctx) => ({
    formula:
      typeof options?.formula === 'string'
        ? options.formula.replace(/\{([0-9a-f-]{36})\}/gi, (match, id: string) => {
            const field = ctx.fields.find((item) => item.id === id)
            return field ? `{${field.name}}` : match
          })
        : '',
  }),
  build: ({ formula }) => ({ formula }),
  Editor: ({ draft, onChange, env, t }) => (
    <section className="space-y-2 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
      <label htmlFor="field-formula" className="block text-xs font-medium">
        {t.fieldModalFormulaLabel}
      </label>
      <textarea
        id="field-formula"
        className={inputClassName}
        value={draft.formula}
        onChange={(e) => onChange({ formula: e.target.value })}
        aria-invalid={Boolean(env.error)}
        aria-describedby={env.error ? 'formula-error' : undefined}
      />
      <p className="text-xs text-[var(--db-text-muted)]">
        {fill(t.fieldModalFormulaHint, { example: '{Price} * 2' })}
      </p>
      <AiFormulaSuggest
        tableId={env.tableId}
        fieldId={env.mode === 'edit' ? env.fieldId : undefined}
        onFormula={(formula) => onChange({ formula })}
      />
      {env.error ? (
        <p id="formula-error" role="alert" className="text-sm text-red-600">
          {env.error}
        </p>
      ) : null}
    </section>
  ),
}
