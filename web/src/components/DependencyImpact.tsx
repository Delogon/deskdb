import type { Impact } from '../lib/api/generated'
import { fill, useI18n } from '../lib/i18n'

interface DependencyImpactProps {
  /** What depends on the field about to change. Absent while it loads. */
  impact: Impact | undefined
}

/**
 * Lists what depends on a field before a change would touch it: the fields
 * that read it directly, by name and table, and what depends on those. A
 * change that would leave one of them computing from something else is
 * refused by the server, so the list is what the user has to resolve first.
 */
export function DependencyImpact({ impact }: DependencyImpactProps) {
  const { t } = useI18n()
  if (!impact) return null
  const direct = impact.direct ?? []
  const transitive = impact.transitive ?? []
  if (impact.total === 0) {
    return <p className="text-[var(--db-text-muted)]">{t.impactNone}</p>
  }
  const indirect = transitive.map((item) =>
    fill(t.impactReader, { name: item.name, table: item.tableName }),
  )
  return (
    <div
      role="status"
      className="space-y-2 rounded-lg border border-[var(--db-warning)]/50 bg-[var(--db-bg)] px-3 py-2 text-sm"
    >
      <p className="font-medium">
        {impact.total === 1 ? t.impactSingle : fill(t.impactMany, { count: impact.total })}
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
          {fill(transitive.length === 1 ? t.impactTransitiveOne : t.impactTransitive, {
            count: transitive.length,
            names: indirect.join(', '),
          })}
        </p>
      ) : null}
    </div>
  )
}
