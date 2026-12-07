// A reference field of a time series in the record drawer (M7-D07): the record
// it names, a search box over the target table to choose another one, and a
// button to clear it. The value saved is the record's id, as before.
import { useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useTable } from '../lib/api/queries'
import { useI18n } from '../lib/i18n'
import { primaryField } from '../lib/links'
import { RecordFinder } from './RecordFinder'

interface ReferenceFieldProps {
  field: {
    id: string
    name: string
    options?: unknown
    linkLabels?: Readonly<Record<string, string>>
  }
  value: unknown
  onSave: (value: string | null) => Promise<void>
}

const smallButton =
  'inline-flex min-h-7 items-center rounded-md border border-[var(--db-border)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

export function ReferenceField({ field, value, onSave }: ReferenceFieldProps) {
  const { t } = useI18n()
  const targetId = (field.options as Record<string, unknown> | null | undefined)?.tableId
  const target = useTable(typeof targetId === 'string' && targetId ? targetId : undefined)
  const [picked, setPicked] = useState<{ id: string; label: string } | null>(null)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const id = typeof value === 'string' && value ? value : null

  const save = async (next: string | null) => {
    setPending(true)
    setError(null)
    try {
      await onSave(next)
    } catch (err) {
      setError(describeError(err))
    } finally {
      setPending(false)
    }
  }

  const label = id
    ? ((picked?.id === id ? picked.label : undefined) ?? field.linkLabels?.[id] ?? id.slice(0, 8))
    : null

  return (
    <div className="space-y-1.5">
      <p className="text-sm font-medium">{field.name}</p>
      <div className="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--db-border)] p-2.5">
        {label ? (
          <>
            <span className="text-sm">{label}</span>
            <button
              type="button"
              className={smallButton}
              disabled={pending}
              onClick={() => void save(null)}
            >
              {t.referenceClear}
            </button>
          </>
        ) : (
          <span className="text-xs text-[var(--db-text-muted)]">{t.referenceNone}</span>
        )}
        {typeof targetId === 'string' && target.data ? (
          <RecordFinder
            tableId={targetId}
            primaryId={primaryField(target.data)?.id}
            label={t.referenceChoose}
            onPick={(record) => {
              setPicked(record)
              void save(record.id)
            }}
          />
        ) : null}
      </div>
      {error ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
    </div>
  )
}
