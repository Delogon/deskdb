import type { Impact } from '../lib/api/generated'
import { fill, plural, useI18n } from '../lib/i18n'

interface DependencyImpactProps {
  /** What depends on the field or table about to change. Absent while it loads. */
  impact: Impact | undefined
  /**
   * Whether the impact is of a field or of a table. A table's readers are
   * the links of other tables and the readers of its fields, so the sentences
   * differ; the list is the same.
   */
  subject?: 'field' | 'table'
}

/**
 * Lists what depends on a field before a change would touch it: the fields
 * that read it directly, by name and table, and what depends on those. A
 * change that would leave one of them computing from something else is
 * refused by the server, so the list is what the user has to resolve first.
 */
export function DependencyImpact({ impact, subject = 'field' }: DependencyImpactProps) {
  const { t, locale } = useI18n()
  if (!impact) return null
  const direct = impact.direct ?? []
  const transitive = impact.transitive ?? []
  if (impact.total === 0) {
    return (
      <p className="text-[var(--db-text-muted)]">
        {subject === 'table' ? t.tableImpactNone : t.impactNone}
      </p>
    )
  }
  const single = subject === 'table' ? t.tableImpactSingle : t.impactSingle
  const many = subject === 'table' ? t.tableImpactMany : t.impactMany
  const indirect = transitive.map((item) =>
    fill(t.impactReader, { name: item.name, table: item.tableName }),
  )
  return (
    <div
      role="status"
      className="space-y-2 rounded-lg border border-[var(--db-warning)]/50 bg-[var(--db-bg)] px-3 py-2 text-sm"
    >
      <p className="font-medium">
        {plural(locale, impact.total, { one: single, other: fill(many, { count: impact.total }) })}
      </p>
      <ul className="list-disc space-y-0.5 pl-5">
        {direct.map((item) => (
          <li key={item.fieldId}>
            {fill(t.impactReader, { name: item.name, table: item.tableName })}
          </li>
        ))}
      </ul>
      {transitive.length > 0 ? (
        <p className="text-[var(--db-text-muted)]">
          {fill(
            plural(locale, transitive.length, {
              one: t.impactTransitiveOne,
              other: t.impactTransitive,
            }),
            {
              count: transitive.length,
              names: indirect.join(', '),
            },
          )}
        </p>
      ) : null}
    </div>
  )
}
