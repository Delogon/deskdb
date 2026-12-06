// M6-A15: the switch that opens a base to read-only SQL for agents. Shown to
// workspace owners only; the server checks again.
import { useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useSetSqlAccess, useSetSqlPersonalData, useSqlAccess } from '../lib/api/sqlAccess'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

const button =
  'rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

export function SqlAccessPanel({ baseId, open }: { baseId: string; open: boolean }) {
  const { t } = useI18n()
  const state = useSqlAccess(baseId, open)
  const change = useSetSqlAccess(baseId)
  const personal = useSetSqlPersonalData(baseId)
  const data = state.data
  const error = state.error ?? change.error ?? personal.error
  return (
    <div className="space-y-3 text-sm">
      <p>{t.sqlAccessIntro}</p>
      <p className="text-[var(--db-text-muted)]">{t.sqlAccessLimits}</p>
      <p className="text-[var(--db-text-muted)]">{t.sqlAccessCatalog}</p>
      {error ? (
        <p role="alert" className="text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {state.isPending ? <p role="status">{t.loading}</p> : null}
      {data ? (
        <>
          {!data.available ? (
            <p role="status" className="text-[var(--db-danger)]">
              {data.unavailableReason ?? t.sqlAccessUnavailable}
            </p>
          ) : null}
          <p role="status">
            {data.enabled ? fill(t.sqlAccessOn, { schema: data.schema }) : t.sqlAccessOff}
          </p>
          <button
            type="button"
            className={button}
            disabled={change.isPending || (!data.enabled && !data.available)}
            onClick={() => change.mutate(!data.enabled)}
          >
            {data.enabled ? t.sqlAccessClose : t.sqlAccessOpen}
          </button>
          {data.enabled ? (
            <div className="space-y-1 border-t border-[var(--db-border)] pt-3">
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  checked={data.personalData}
                  disabled={personal.isPending}
                  onChange={(e) =>
                    personal.mutate({ enabled: true, personalData: e.target.checked })
                  }
                />
                <span>{t.sqlAccessPersonal}</span>
              </label>
              <p className="text-[var(--db-text-muted)]">{t.sqlAccessPersonalHelp}</p>
            </div>
          ) : null}
        </>
      ) : null}
    </div>
  )
}

/** The button in the base's header and its dialog. */
export function SqlAccessButton({ baseId, baseName }: { baseId: string; baseName: string }) {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="shrink-0 rounded-md px-2 py-1 text-xs text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
      >
        {t.sqlAccessButton}
      </button>
      <Modal
        open={open}
        onClose={() => setOpen(false)}
        title={fill(t.sqlAccessTitle, { name: baseName })}
        closeLabel={t.close}
        maxWidthClass="max-w-xl"
      >
        <SqlAccessPanel baseId={baseId} open={open} />
      </Modal>
    </>
  )
}
