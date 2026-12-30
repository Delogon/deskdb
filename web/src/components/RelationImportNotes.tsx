// M8-P17: what the import preview says about columns that name records of
// another table.
import type { ImportReferenceSuggestion } from '../lib/api/generated'
import { fill } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'

export function RelationImportNotes({
  references,
  headers,
}: {
  references: readonly ImportReferenceSuggestion[]
  headers: readonly string[]
}) {
  const text = useSuggestionText()
  if (references.length === 0) return null
  return (
    <section
      aria-label={text.relationImportTitle}
      className="space-y-1 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3 text-xs"
    >
      <h3 className="text-sm font-semibold">{text.relationImportTitle}</h3>
      <ul className="list-disc space-y-0.5 pl-4 break-words">
        {references.map((r) => (
          <li key={r.column}>
            {fill(text.relationImportColumn, {
              column: headers[r.column] ?? '',
              target: r.targetTableName,
              key: r.keyFieldName,
              matched: r.matched,
              distinct: r.distinct,
              percent: r.percent,
            })}{' '}
            {r.list ? text.relationImportList : null}{' '}
            {(r.examples ?? []).length > 0
              ? fill(text.relationImportExamples, { values: (r.examples ?? []).join(', ') })
              : null}
          </li>
        ))}
      </ul>
      <p className="text-[var(--db-text-muted)]">{text.relationImportAfter}</p>
    </section>
  )
}
