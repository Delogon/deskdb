import { useId } from 'react'
import {
  headingClassName,
  inputClassName,
  type OptionEditor,
  type Options,
  sectionClassName,
} from './types'

type NumberFormat = 'integer' | 'decimal' | 'percent' | 'currency'

export interface NumberDraft {
  format: NumberFormat
  precision: number
  currency: string
}

const CURRENCY_PRESETS = ['EUR', 'USD', 'GBP', 'CHF'] as const

function parse(options?: Options): NumberDraft {
  const raw = options?.format
  const format: NumberFormat =
    raw === 'decimal' || raw === 'percent' || raw === 'currency' ? raw : 'integer'
  const precision =
    format === 'integer'
      ? 0
      : typeof options?.precision === 'number' && Number.isFinite(options.precision)
        ? Math.max(0, Math.min(10, Math.floor(options.precision)))
        : 2
  const currency =
    typeof options?.currency === 'string' && /^[A-Za-z]{3}$/.test(options.currency.trim())
      ? options.currency.trim().toUpperCase()
      : 'EUR'
  return { format, precision, currency }
}

export const numberOptions: OptionEditor<NumberDraft> = {
  parse,
  build: ({ format, precision, currency }) => {
    if (format === 'integer') return { format: 'integer', precision: 0 }
    if (format === 'currency') return { format, precision, currency }
    return { format, precision }
  },
  validate: ({ format, currency }, t) =>
    format === 'currency' && !/^[A-Z]{3}$/.test(currency) ? t.fieldModalInvalidCurrency : undefined,
  Editor: ({ draft, onChange, t }) => {
    const formatId = useId()
    const precisionId = useId()
    const currencyId = useId()
    return (
      <section className={sectionClassName}>
        <h2 className={headingClassName}>{t.fieldModalConfiguration}</h2>
        <div className="grid gap-3 sm:grid-cols-2">
          <div>
            <label htmlFor={formatId} className="mb-1 block text-xs font-medium">
              {t.fieldModalNumberFormat}
            </label>
            <select
              id={formatId}
              value={draft.format}
              onChange={(e) => {
                const format = e.target.value as NumberFormat
                const precision =
                  format === 'integer'
                    ? 0
                    : draft.format === 'integer' && draft.precision === 0
                      ? 2
                      : draft.precision
                onChange({ ...draft, format, precision })
              }}
              className={inputClassName}
            >
              <option value="integer">{t.fieldModalFormatInteger}</option>
              <option value="decimal">{t.fieldModalFormatDecimal}</option>
              <option value="percent">{t.fieldModalFormatPercent}</option>
              <option value="currency">{t.fieldModalFormatCurrency}</option>
            </select>
          </div>

          {draft.format !== 'integer' ? (
            <div>
              <label htmlFor={precisionId} className="mb-1 block text-xs font-medium">
                {t.fieldModalPrecision}
              </label>
              <input
                id={precisionId}
                type="number"
                min={0}
                max={10}
                step={1}
                value={draft.precision}
                onChange={(e) => {
                  const val = Number.parseInt(e.target.value, 10)
                  onChange({
                    ...draft,
                    precision: Number.isNaN(val) ? 0 : Math.max(0, Math.min(10, val)),
                  })
                }}
                className={inputClassName}
              />
            </div>
          ) : null}
        </div>

        {draft.format === 'currency' ? (
          <div className="space-y-1.5">
            <label htmlFor={currencyId} className="block text-xs font-medium">
              {t.fieldModalCurrency}
            </label>
            <div className="flex flex-wrap items-center gap-2">
              <input
                id={currencyId}
                type="text"
                maxLength={3}
                value={draft.currency}
                onChange={(e) =>
                  onChange({
                    ...draft,
                    currency: e.target.value
                      .toUpperCase()
                      .replace(/[^A-Z]/g, '')
                      .slice(0, 3),
                  })
                }
                className="w-24 rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 font-mono text-sm uppercase text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
              />
              <div className="flex flex-wrap gap-1.5">
                {CURRENCY_PRESETS.map((code) => (
                  <button
                    key={code}
                    type="button"
                    aria-pressed={draft.currency === code}
                    onClick={() => onChange({ ...draft, currency: code })}
                    className={`rounded-md border px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] ${
                      draft.currency === code
                        ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                        : 'border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
                    }`}
                  >
                    {code}
                  </button>
                ))}
              </div>
            </div>
          </div>
        ) : null}
      </section>
    )
  },
}
