import type { Field, Table } from '../../../lib/api/generated'
import { useRecord } from '../../../lib/api/queries'

export const primaryField = (table: Table | undefined): Field | undefined =>
  table?.fields?.find((field) => field.isPrimary)

/**
 * What a chosen record is called. Undefined while it loads, null when the
 * viewer cannot see it.
 */
export function useRecordLabel(
  table: Table | undefined,
  recordId: string,
  untitled: string,
): string | null | undefined {
  const record = useRecord(table?.id, recordId)
  if (record.isError) return null
  if (!record.data) return undefined
  const primary = primaryField(table)
  const value = primary ? record.data.values?.[primary.id] : undefined
  return value == null || value === '' ? untitled : String(value)
}
