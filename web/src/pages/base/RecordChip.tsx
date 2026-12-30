import { X } from 'lucide-react'
import { Button } from '../../components/ui'
import type { Table } from '../../lib/api/generated'
import { fill, useI18n } from '../../lib/i18n'
import { usePageText } from '../../locales/pages'
import { useRecordLabel } from './blocks/recordLabel'

/** A chosen record by name, with a button that takes it away. */
export function RecordChip({
  table,
  recordId,
  onRemove,
}: {
  table: Table
  recordId: string
  onRemove: () => void
}) {
  const { t } = useI18n()
  const text = usePageText()
  const label = useRecordLabel(table, recordId, t.viewUntitled)
  const name = label === null ? text.pageNotAvailable : (label ?? t.loading)
  return (
    <span className="inline-flex max-w-full items-center gap-1 rounded-md bg-[var(--db-surface-muted)] py-0.5 pl-2 text-sm">
      <span className="min-w-0 break-words">{name}</span>
      <Button variant="icon" aria-label={fill(text.pageFormRemove, { name })} onClick={onRemove}>
        <X size={14} aria-hidden="true" />
      </Button>
    </span>
  )
}
