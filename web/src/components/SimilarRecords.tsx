import { useSimilarRecords } from '../lib/api/searchMeaning'
import { useI18n } from '../lib/i18n'

// M7-D16: the records most like the open one, from its own vectors. Nothing
// shows when the table has no field made searchable by meaning.

export function SimilarRecords({
  tableId,
  recordId,
  onOpen,
}: {
  tableId: string
  recordId: string
  onOpen: (recordId: string) => void
}) {
  const { t } = useI18n()
  const similar = useSimilarRecords(tableId, recordId)
  const results = similar.data?.results ?? []
  if (similar.isPending || similar.isError || results.length === 0) return null
  return (
    <section aria-labelledby="similar-records-title" className="space-y-2">
      <h3 id="similar-records-title" className="text-sm font-semibold">
        {t.similarRecords}
      </h3>
      <p className="text-xs text-[var(--db-text-muted)]">{t.similarRecordsHint}</p>
      <ul className="space-y-1">
        {results.map((record) => (
          <li key={record.id}>
            <button
              type="button"
              onClick={() => onOpen(record.id)}
              className="flex w-full items-center justify-between gap-3 rounded-md px-2 py-1.5 text-left text-sm hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              <span className="truncate">{record.name || t.viewUntitled}</span>
              <span className="shrink-0 text-xs text-[var(--db-text-muted)]">{record.field}</span>
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}
