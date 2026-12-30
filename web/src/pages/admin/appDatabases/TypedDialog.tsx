// The dialogs of the steps that replace or delete an app database: each needs
// the database's name typed.
import { type FormEvent, type ReactNode, useState } from 'react'
import { Modal } from '../../../components/Modal'
import { Button, Field, TextInput } from '../../../components/ui'
import {
  type AppDatabase,
  type AppDatabaseArchive,
  useAppDatabaseBackups,
} from '../../../lib/api/pgAccess'
import { fill, useI18n } from '../../../lib/i18n'
import { usePgText } from '../../../locales/pgaccess'
import { ErrorNote, formatBytes } from '../shared'

interface Props {
  database: AppDatabase
  pending: boolean
  error: unknown
  onRetry: () => void
  onClose: () => void
}

export function TypedDialog({
  database,
  title,
  warning,
  submitLabel,
  ready = true,
  pending,
  error,
  onSubmit,
  onRetry,
  onClose,
  children,
}: Props & {
  title: string
  warning: string
  submitLabel: string
  /** Whether what else the dialog asks for is there. */
  ready?: boolean
  onSubmit: (confirmDatabase: string) => void
  children?: ReactNode
}) {
  const p = usePgText()
  const { t } = useI18n()
  const [typed, setTyped] = useState('')
  const matches = typed === database.database && ready
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (matches && !pending) onSubmit(typed)
  }
  return (
    <Modal open onClose={onClose} title={title} closeLabel={t.close}>
      {/* Outside the form: the sign-in confirmation has a form of its own. */}
      <ErrorNote error={error} onRetry={onRetry} />
      <form onSubmit={submit} className="space-y-3 text-sm">
        <p className="text-[var(--db-danger)]">{warning}</p>
        {children}
        <Field label={fill(p.dropType, { name: database.database })}>
          <TextInput
            value={typed}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setTyped(e.target.value)}
          />
        </Field>
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="quiet" onClick={onClose}>
            {p.cancel}
          </Button>
          <Button
            type="submit"
            variant="danger"
            disabled={!matches}
            aria-disabled={pending || undefined}
          >
            {submitLabel}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

/** Picks one of the stored backups that hold the database, the newest first. */
export function RestoreDialog({
  onRestore,
  ...props
}: Props & { onRestore: (backupId: string, confirmDatabase: string) => void }) {
  const p = usePgText()
  const { t, locale } = useI18n()
  const { database } = props
  const query = useAppDatabaseBackups(database.name)
  const archives = query.data?.archives
  const [picked, setPicked] = useState('')
  const backupId = picked || archives?.[0]?.id || ''
  const describe = (a: AppDatabaseArchive) =>
    new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
      new Date(a.finishedAt),
    )
  return (
    <TypedDialog
      {...props}
      title={fill(p.restoreBackupTitle, { name: database.database })}
      warning={p.restoreBackupWarning}
      submitLabel={p.restoreBackupSubmit}
      ready={backupId !== ''}
      onSubmit={(confirmDatabase) => onRestore(backupId, confirmDatabase)}
    >
      <ErrorNote error={query.error} />
      {query.isPending ? <p role="status">{t.loading}</p> : null}
      {archives?.length === 0 ? (
        <p role="status">{fill(p.restoreBackupNone, { name: database.database })}</p>
      ) : null}
      {archives?.length ? (
        <fieldset className="max-h-56 space-y-1 overflow-y-auto">
          <legend className="mb-1 font-medium">{p.restoreBackupPick}</legend>
          {archives.map((a) => (
            <label key={a.id} className="flex cursor-pointer items-start gap-2 py-1">
              <input
                type="radio"
                name="backup"
                className="mt-1"
                checked={a.id === backupId}
                onChange={() => setPicked(a.id)}
              />
              <span className="min-w-0">
                <span className="block">{describe(a)}</span>
                <span className="block text-xs break-all text-[var(--db-text-muted)]">
                  {p[`archive_${a.kind}`]},{' '}
                  {fill(p.archiveSize, { size: formatBytes(a.sizeBytes, locale) })}, {a.name}
                </span>
              </span>
            </label>
          ))}
        </fieldset>
      ) : null}
    </TypedDialog>
  )
}
