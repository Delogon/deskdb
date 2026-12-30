// The button in the base's header. It is part of the first load of a table, so
// everything behind it is loaded when it is first pressed.
import { useState } from 'react'
import { useI18n } from '../../lib/i18n'
import { lazyDialog } from '../../lib/lazyDialog'

export const PgAccessDialog = lazyDialog(() =>
  import('./PgAccessDialog').then((m) => m.PgAccessDialog),
)

export function PgAccessButton({ baseId, baseName }: { baseId: string; baseName: string }) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="shrink-0 rounded-md px-2 py-1 text-xs text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
      >
        {t.pgAccessButton}
      </button>
      <PgAccessDialog
        open={open}
        onClose={() => setOpen(false)}
        baseId={baseId}
        baseName={baseName}
      />
    </>
  )
}
