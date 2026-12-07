import { useState } from 'react'
import { useI18n } from '../lib/i18n'
import { looksLikeReadings } from '../lib/shapeHint'
import { ConvertTableDialog } from './ConvertTableDialog'

/**
 * M7-D17: one unobtrusive line on an empty standard table that is named like
 * a log of readings and has a date-and-time field and number fields. It opens
 * the conversion dialog of the table; nothing happens by itself.
 */
export function TimeSeriesHint({
  tableId,
  name,
  fieldTypes,
  standard,
  empty,
}: {
  tableId: string
  name: string
  fieldTypes: readonly string[]
  standard: boolean
  empty: boolean
}) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  if (!standard || !empty || !looksLikeReadings(name, fieldTypes)) return null
  return (
    <>
      <p className="flex flex-wrap items-center gap-2 text-xs text-[var(--db-text-muted)]">
        {t.tableHintTimeSeries}
        <button
          type="button"
          className="font-medium text-[var(--db-accent)] underline"
          onClick={() => setOpen(true)}
        >
          {t.tableHintTimeSeriesAction}
        </button>
      </p>
      {open ? (
        <ConvertTableDialog tableId={tableId} name={name} onClose={() => setOpen(false)} />
      ) : null}
    </>
  )
}
