import { type FormEvent, useEffect, useId, useState } from 'react'
import { useI18n } from '../lib/i18n'
import { Modal } from './Modal'

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

interface TableCreateDialogProps {
  open: boolean
  onClose: () => void
  /** A change is under way: the form waits for it. */
  pending?: boolean
  /** What the server said when it refused the last name. */
  error?: string
  /** Creates the table and closes the dialog when it succeeded. */
  onCreate: (name: string) => Promise<void>
}

/** Asks for a name and creates a table with it. */
export function TableCreateDialog({
  open,
  onClose,
  pending = false,
  error,
  onCreate,
}: TableCreateDialogProps) {
  const { t } = useI18n()
  const [name, setName] = useState('')
  const nameId = useId()

  // Every opening starts with an empty name.
  useEffect(() => {
    if (open) setName('')
  }, [open])

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const trimmed = name.trim()
    if (!trimmed || pending) return
    await onCreate(trimmed)
  }

  return (
    <Modal open={open} onClose={onClose} title={t.createTableTitle} closeLabel={t.close}>
      <form onSubmit={submit} className="space-y-4">
        {error ? (
          <div
            role="alert"
            className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
          >
            {error}
          </div>
        ) : null}

        <div>
          <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
            {t.tableName}
          </label>
          <input
            id={nameId}
            type="text"
            required
            maxLength={120}
            value={name}
            onChange={(event) => setName(event.target.value)}
            className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          />
        </div>

        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className={button}>
            {t.cancel}
          </button>
          <button
            type="submit"
            disabled={pending}
            className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.create}
          </button>
        </div>
      </form>
    </Modal>
  )
}
