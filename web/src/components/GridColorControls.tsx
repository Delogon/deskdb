import type { GridUser } from '@datenbank/grid'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import type { Field, Filter, GridColorRule } from '../lib/api/generated'
import { useI18n } from '../lib/i18n'
import { DEFAULT_SELECT_COLOR, SELECT_COLORS, selectColorName } from '../lib/selectColors'
import { GridFilters } from './GridFilters'

interface GridColorControlsProps {
  fields: readonly Field[]
  users?: readonly GridUser[]
  fieldId?: string
  rules: readonly GridColorRule[]
  onFieldChange: (field: string | undefined) => void
  onRuleChange: (edit: (rules: readonly GridColorRule[]) => GridColorRule[]) => void
}

type Draft = {
  index: number
  fieldId?: string
  filter?: Filter
  color: string
}

const control =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1.5 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const action =
  'inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

export function GridColorControls({
  fields,
  users,
  fieldId,
  rules,
  onFieldChange,
  onRuleChange,
}: GridColorControlsProps) {
  const { t, locale } = useI18n()
  const [draft, setDraft] = useState<Draft | null>(null)

  const save = () => {
    if (!draft?.filter) return
    const { index, color, fieldId, filter } = draft
    const rule: GridColorRule = { color, fieldId, filter }
    onRuleChange((current) =>
      index < 0 && current.length < 20
        ? [...current, rule]
        : current.map((item, i) => (i === index ? rule : item)),
    )
    setDraft(null)
  }

  return (
    <div className="space-y-3">
      <label className="block space-y-1 text-xs font-medium">
        <span>{t.gridColorByOption}</span>
        <select
          className={control}
          value={fieldId ?? ''}
          onChange={(e) => onFieldChange(e.target.value || undefined)}
        >
          <option value="">{t.gridColorNone}</option>
          {fields
            .filter((field) => field.type === 'singleSelect' || field.type === 'multiSelect')
            .map((field) => (
              <option key={field.id} value={field.id}>
                {field.name}
              </option>
            ))}
        </select>
      </label>

      {rules.map((rule, index) => {
        const label = fields.find((field) => field.id === rule.fieldId)?.name ?? t.gridColorWholeRow
        return (
          <div
            key={JSON.stringify(rule)}
            className="flex items-center gap-2 rounded-md border border-[var(--db-border-subtle)] px-2 py-1"
          >
            <span
              className="h-3 w-3 rounded-full"
              aria-hidden="true"
              style={{ backgroundColor: rule.color }}
            />
            <span className="min-w-0 flex-1 truncate text-sm">{label}</span>
            <button
              type="button"
              className={action}
              aria-label={t.gridColorEditRule}
              onClick={() =>
                setDraft({
                  index,
                  fieldId: rule.fieldId,
                  filter: rule.filter ?? undefined,
                  color: rule.color,
                })
              }
            >
              <Pencil size={14} aria-hidden="true" />
            </button>
            <button
              type="button"
              className={action}
              aria-label={t.gridColorRemoveRule}
              onClick={() => {
                onRuleChange((current) => current.filter((_, i) => i !== index))
                setDraft(null)
              }}
            >
              <Trash2 size={14} aria-hidden="true" />
            </button>
          </div>
        )
      })}

      {draft ? (
        <div className="space-y-3 rounded-lg border border-[var(--db-border)] p-2.5">
          <label className="block space-y-1 text-xs font-medium">
            <span>{t.gridColorTarget}</span>
            <select
              className={control}
              value={draft.fieldId ?? ''}
              onChange={(e) => setDraft({ ...draft, fieldId: e.target.value || undefined })}
            >
              <option value="">{t.gridColorWholeRow}</option>
              {fields.map((field) => (
                <option key={field.id} value={field.id}>
                  {field.name}
                </option>
              ))}
            </select>
          </label>
          <fieldset className="flex flex-wrap gap-1.5">
            <legend className="mb-1 text-xs font-medium">{t.gridColorSwatches}</legend>
            {SELECT_COLORS.map((item) => {
              const name = selectColorName(item.hex, locale)
              return (
                <button
                  key={item.hex}
                  type="button"
                  aria-label={name}
                  title={name}
                  aria-pressed={draft.color === item.hex}
                  className="h-6 w-6 rounded-full border border-[var(--db-border)] aria-pressed:ring-2 aria-pressed:ring-[var(--db-accent)] aria-pressed:ring-offset-1 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                  style={{ backgroundColor: item.hex }}
                  onClick={() => setDraft({ ...draft, color: item.hex })}
                />
              )
            })}
          </fieldset>
          <GridFilters
            key={draft.index}
            fields={fields}
            users={users}
            filter={draft.filter}
            onChange={(filter) => setDraft((current) => current && { ...current, filter })}
          />
          <div className="flex justify-end gap-1">
            <button type="button" className={action} onClick={() => setDraft(null)}>
              {t.cancel}
            </button>
            <button type="button" className={action} disabled={!draft.filter} onClick={save}>
              {t.save}
            </button>
          </div>
        </div>
      ) : (
        <button
          type="button"
          className={action}
          disabled={rules.length >= 20}
          onClick={() => setDraft({ index: -1, color: DEFAULT_SELECT_COLOR })}
        >
          <Plus size={14} aria-hidden="true" />
          {t.gridColorAddRule}
        </button>
      )}
    </div>
  )
}
