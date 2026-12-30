// M8-P17: what the import preview says about columns that name records of
// another table.
import { useQuery } from '@tanstack/react-query'
import type { ImportReferenceSuggestion } from '../lib/api/generated'
import { tableOptions } from '../lib/api/queries'
import { fill } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'

export function RelationImportNotes({
  references,
  headers,
  tableId,
}: {
  references: readonly ImportReferenceSuggestion[]
  headers: readonly string[]
  /** The table the file goes into, so that the base's suggestions can be linked. */
  tableId?: string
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
      <p className="text-[var(--db-text-muted)]">
        {text.relationImportAfter} {tableId ? <SuggestionsLink tableId={tableId} /> : null}
      </p>
    </section>
  )
}

/** In a new window: the import is still under way in this one. */
function SuggestionsLink({ tableId }: { tableId: string }) {
  const text = useSuggestionText()
  const baseId = useQuery(tableOptions(tableId)).data?.baseId
  if (!baseId) return null
  return (
    <a
      href={`/bases/${baseId}?tab=suggestions`}
      target="_blank"
      rel="noopener"
      className="text-[var(--db-accent)] underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
    >
      {text.allSuggestions}
    </a>
  )
}
