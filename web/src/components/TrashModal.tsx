import { useParams } from '@tanstack/react-router'
import { RotateCcw, Trash2 } from 'lucide-react'
import { describe as describeError } from '../lib/api/errors'
import { useBase, usePurgeTrash, useRestoreTrash, useTrash } from '../lib/api/queries'
import { type Messages, useI18n } from '../lib/i18n'
import { usePermissionsIn } from '../lib/permissions'
import { Modal } from './Modal'
import { useToast } from './Toast'

/** The name of a kind of trash entry, as the catalogue has it. */
export function trashKindLabel(kind: string, t: Messages): string {
  switch (kind) {
    case 'base':
      return t.kindBase
    case 'table':
      return t.kindTable
    case 'field':
      return t.kindField
    case 'record':
      return t.kindRecord
    case 'view':
      return t.trashKindView
    case 'page':
      return t.trashKindPage
    default:
      return kind
  }
}

export function TrashModal({
  open,
  onClose,
  workspaceId,
}: {
  open: boolean
  onClose: () => void
  workspaceId: string | undefined
}) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const trash = useTrash(workspaceId, open)
  const restore = useRestoreTrash(workspaceId)
  const purge = usePurgeTrash(workspaceId)
  // Inside a base, its role decides (a base role may replace the workspace role).
  const { baseId } = useParams({ strict: false }) as { baseId?: string }
  const base = useBase(baseId)
  const { can } = usePermissionsIn(workspaceId, base.data)

  const kindLabel = (kind: string) => trashKindLabel(kind, t)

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
        <output className="block space-y-2 py-2" aria-busy="true">
          <span className="sr-only">{t.loading}</span>
          <div className="h-14 rounded-lg bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
          <div className="h-14 rounded-lg bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
        </output>
      ) : !trash.data || trash.data.length === 0 ? (
        <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-[var(--db-border)] bg-[var(--db-bg)] py-10 text-center">
          <Trash2 aria-hidden="true" className="mb-2 h-6 w-6 text-[var(--db-text-muted)]/60" />
          <p className="text-sm text-[var(--db-text-muted)]">{t.trashEmpty}</p>
        </div>
      ) : (
        <ul className="max-h-96 divide-y divide-[var(--db-border-subtle)] overflow-y-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)]">
          {trash.data.map((item) => (
            <li
              key={item.id}
              className="flex items-center justify-between gap-3 px-3.5 py-2.5 transition-colors hover:bg-[var(--db-surface-hover)]"
            >
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="rounded-md bg-[var(--db-surface-muted)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--db-text-muted)]">
                    {kindLabel(item.kind)}
                  </span>
                  <span className="truncate text-sm font-medium">{item.label}</span>
                </div>
                <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
                  {new Intl.DateTimeFormat(locale, {
                    dateStyle: 'medium',
                    timeStyle: 'short',
                  }).format(new Date(item.deletedAt))}
                </p>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                {can('trash.restore') ? (
                  <button
                    type="button"
                    disabled={restore.isPending || purge.isPending}
                    onClick={() =>
                      restore.mutate(item.id, {
                        onSuccess: () => notify(t.restoredFromTrash),
                      })
                    }
                    className="inline-flex min-h-7 items-center gap-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                  >
                    <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
                    {t.restore}
                  </button>
                ) : null}
                {can('trash.purge') ? (
                  <button
                    type="button"
                    disabled={restore.isPending || purge.isPending}
                    onClick={() =>
                      purge.mutate(item.id, {
                        onSuccess: () => notify(t.purgedFromTrash, 'info'),
                      })
                    }
                    aria-label={`${t.purge} ${item.label}`}
                    className="inline-flex min-h-7 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-[var(--db-danger)] transition-colors hover:bg-[var(--db-danger-soft)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
                  >
                    <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                ) : null}
              </div>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  )
}
