import { describe as describeError } from '../lib/api/errors'
import { useFieldImpact } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { DependencyImpact } from './DependencyImpact'
import { Modal } from './Modal'

export interface FieldTrashDialogField {
  id: string
  name: string
}

interface FieldTrashDialogProps {
  /** The field to trash, or null when the dialog is closed. */
  field: FieldTrashDialogField | null
  /** Whether the trash request is on its way. */
  pending: boolean
  onClose: () => void
  /** Moves the field to the trash. Only offered while nothing reads it. */
  onConfirm: () => void
}

const secondaryButton =
  'rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'
const dangerButton =
  'rounded-lg border border-[var(--db-danger)]/40 px-4 py-2 text-sm font-medium text-[var(--db-danger)] hover:bg-[var(--db-danger)]/10 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)] disabled:opacity-60'

/**
 * Asks before a field goes to the trash, and shows what depends on it first
 * (docs/DEPENDENCIES.md §3). A field that is read cannot be trashed: the
 * list names what has to be removed or changed, and the server checks again
 * when the request arrives, so a dependent added since the list was shown
 * is still refused.
 */
export function FieldTrashDialog({ field, pending, onClose, onConfirm }: FieldTrashDialogProps) {
  const { t } = useI18n()
  const impact = useFieldImpact(field?.id)
  const total = impact.data?.total ?? 0
  const ready = impact.data !== undefined && total === 0

  return (
    <Modal open={field !== null} onClose={onClose} title={t.fieldTrashTitle} closeLabel={t.close}>
      <div className="space-y-3 text-sm">
        {field ? <p>{fill(t.fieldTrashPrompt, { name: field.name })}</p> : null}
        {impact.isPending ? (
          <p>{t.loading}</p>
        ) : impact.error ? (
          <p role="alert" className="text-[var(--db-danger)]">
            {describeError(impact.error)}
          </p>
        ) : (
          <DependencyImpact impact={impact.data} />
        )}
        <div className="flex flex-wrap justify-end gap-2 border-t border-[var(--db-border-subtle)] pt-3">
          <button type="button" className={secondaryButton} onClick={onClose} disabled={pending}>
            {t.cancel}
          </button>
          <button
            type="button"
            className={dangerButton}
            onClick={onConfirm}
            disabled={pending || !ready}
          >
            {pending ? t.saving : t.fieldTrashConfirm}
          </button>
        </div>
      </div>
    </Modal>
  )
}
