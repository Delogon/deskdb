import { FieldTypeIcon } from '@deskdb/grid'
import { Search } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { useI18n } from '../../lib/i18n'
import {
  categoryLabel,
  FIELD_CATEGORIES,
  FIELD_TYPE_CATALOG,
  type FieldTypeId,
  fieldTypeLabel,
} from './fieldTypeCatalog'

/** The catalogue of field types, grouped, with a search. */
export function FieldTypePicker({
  selected,
  onSelect,
}: {
  selected: string
  onSelect: (type: FieldTypeId) => void
}) {
  const { t } = useI18n()
  const searchId = useId()
  const [query, setQuery] = useState('')

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase()
    return FIELD_CATEGORIES.map((key) => {
      const label = categoryLabel(key, t)
      const items = FIELD_TYPE_CATALOG.filter((meta) => {
        if (meta.category !== key) return false
        if (!q) return true
        return (
          fieldTypeLabel(meta.type, t).toLowerCase().includes(q) ||
          meta.type.toLowerCase().includes(q) ||
          meta.keywords.toLowerCase().includes(q) ||
          label.toLowerCase().includes(q)
        )
      })
      return { key, label, items }
    }).filter((group) => group.items.length > 0)
  }, [query, t])

  return (
    <section className="space-y-2.5 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-sm font-medium text-[var(--db-text)]">{t.fieldType}</span>
        <div className="relative min-w-48 flex-1 sm:max-w-64">
          <label htmlFor={searchId} className="sr-only">
            {t.fieldModalSearchTypesLabel}
          </label>
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--db-text-muted)]"
          />
          <input
            id={searchId}
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t.fieldModalSearchTypesPlaceholder}
            className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] py-1.5 pl-8 pr-3 text-xs text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          />
        </div>
      </div>

      {groups.length === 0 ? (
        <p className="py-4 text-center text-xs text-[var(--db-text-muted)]">
          {t.fieldModalNoMatchingTypes}
        </p>
      ) : (
        <div className="max-h-56 space-y-3 overflow-y-auto pr-1">
          {groups.map((group) => (
            <fieldset key={group.key} className="space-y-1.5">
              <legend className="text-[11px] font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {group.label}
              </legend>
              <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3">
                {group.items.map((meta) => {
                  const active = selected === meta.type
                  return (
                    <button
                      key={meta.type}
                      type="button"
                      aria-pressed={active}
                      onClick={() => onSelect(meta.type)}
                      className={`flex items-center gap-2 rounded-lg border px-2.5 py-2 text-left text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] ${
                        active
                          ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                          : 'border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]'
                      }`}
                    >
                      <FieldTypeIcon type={meta.type} />
                      <span className="truncate">{fieldTypeLabel(meta.type, t)}</span>
                    </button>
                  )
                })}
              </div>
            </fieldset>
          ))}
        </div>
      )}
    </section>
  )
}
