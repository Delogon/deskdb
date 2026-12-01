import { RotateCcw, Trash2 } from 'lucide-react'
import { describe as describeError } from '../lib/api/errors'
import { usePurgeTrash, useRestoreTrash, useTrash } from '../lib/api/queries'
import { useI18n } from '../lib/i18n'
import { Modal } from './Modal'

export function TrashModal({
  open,
  onClose,
  workspaceId,
}: {
  open: boolean
  onClose: () => void
  workspaceId: string | undefined
}) {
  const { t } = useI18n()
  const trash = useTrash(workspaceId, open)
  const restore = useRestoreTrash(workspaceId)
  const purge = usePurgeTrash(workspaceId)

  const kindLabel = (kind: string) => {
    switch (kind) {
      case 'base':
        return t.kindBase
      case 'table':
        return t.kindTable
      case 'field':
        return t.kindField
      case 'record':
        return t.kindRecord
      default:
        return kind
    }
  }

  const error = restore.error ?? purge.error ?? trash.error

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.trash}
      closeLabel={t.close}
      maxWidthClass="max-w-xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.trashSubtitle}</p>

      {error ? (
        <div
          role="alert"
          className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(error)}
        </div>
      ) : null}

      {trash.isPending ? (
        <p className="py-6 text-center text-sm text-[var(--db-text-muted)]">{t.loading}</p>
      ) : !trash.data || trash.data.length === 0 ? (
        <p className="py-8 text-center text-sm text-[var(--db-text-muted)]">{t.trashEmpty}</p>
      ) : (
        <ul className="max-h-96 divide-y divide-[var(--db-border-subtle)] overflow-y-auto rounded-lg border border-[var(--db-border)]">
          {trash.data.map((item) => (
            <li key={item.id} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="rounded bg-[var(--db-surface-muted)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--db-text-muted)]">
                    {kindLabel(item.kind)}
                  </span>
                  <span className="truncate text-sm font-medium">{item.label}</span>
                </div>
                <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
                  {new Intl.DateTimeFormat(undefined, {
                    dateStyle: 'medium',
                    timeStyle: 'short',
                  }).format(new Date(item.deletedAt))}
                </p>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <button
                  type="button"
                  disabled={restore.isPending || purge.isPending}
                  onClick={() => restore.mutate(item.id)}
                  className="inline-flex min-h-7 items-center gap-1 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                >
                  <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
                  {t.restore}
                </button>
                <button
                  type="button"
                  disabled={restore.isPending || purge.isPending}
                  onClick={() => purge.mutate(item.id)}
                  aria-label={`${t.purge} ${item.label}`}
                  className="inline-flex min-h-7 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-[var(--db-danger)] hover:bg-[var(--db-danger-soft)] focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
                >
                  <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  )
}
