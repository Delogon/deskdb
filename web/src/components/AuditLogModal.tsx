import { Download, ScrollText, ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import {
  type AuditEvent,
  type AuditFilter,
  auditGroups,
  downloadAuditCSV,
  useAuditEvents,
  useVerifyAuditLog,
} from '../lib/api/audit'
import { describe as describeError } from '../lib/api/errors'
import { useWorkspaceMembers } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { usePermissions } from '../lib/permissions'
import { Modal } from './Modal'
import { useToast } from './Toast'

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs'

/** A short line about what the event touched, from the details it carries. */
function eventSubject(e: AuditEvent): string {
  const d = e.details ?? {}
  const name = typeof d.name === 'string' ? d.name : typeof d.label === 'string' ? d.label : ''
  if (e.action === 'member.role_change' && typeof d.from === 'string' && typeof d.to === 'string') {
    return `${d.from} → ${d.to}`
  }
  if (typeof d.count === 'number') return name ? `${name} (${d.count})` : String(d.count)
  return name
}

/**
 * The workspace audit log, for owners and admins: who did what and when,
 * filtered by person, kind of action and days, with a CSV export of the same
 * range. The server records every export in the log.
 */
export function AuditLogModal({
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
  const { can } = usePermissions(workspaceId)
  const allowed = can('audit.read')
  const [filter, setFilter] = useState<AuditFilter>({})
  const [exporting, setExporting] = useState(false)
  const events = useAuditEvents(workspaceId, filter, open && allowed)
  const members = useWorkspaceMembers(open && allowed ? workspaceId : undefined)

  const set = (patch: Partial<AuditFilter>) => setFilter((f) => ({ ...f, ...patch }))
  const rows = events.data?.pages.flatMap((p) => p.events ?? []) ?? []
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

  const verify = useVerifyAuditLog(workspaceId)
  const verdict = verify.data
  const reasons: Record<string, string> = {
    content_changed: t.auditVerifyContentChanged,
    link_broken: t.auditVerifyLinkBroken,
    gap: t.auditVerifyGap,
    start_missing: t.auditVerifyStartMissing,
    hash_missing: t.auditVerifyHashMissing,
    anchor_mismatch: t.auditVerifyAnchorMismatch,
    tail_missing: t.auditVerifyTailMissing,
    bad_signature: t.auditVerifyBadSignature,
    marker_mismatch: t.auditVerifyMarkerMismatch,
  }

  const exportCSV = async () => {
    if (!workspaceId) return
    setExporting(true)
    try {
      await downloadAuditCSV(workspaceId, filter)
      notify(t.auditExported)
      void events.refetch()
    } catch (err) {
      notify(err instanceof Error ? err.message : t.auditExportFailed, 'error')
    } finally {
      setExporting(false)
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.auditLog}
      closeLabel={t.close}
      maxWidthClass="max-w-3xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.auditSubtitle}</p>
      {!allowed ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.auditNotAllowed}</p>
      ) : (
        <>
          <fieldset className="mb-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
            <legend className="sr-only">{t.auditFilters}</legend>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditFilterActor}
              <select
                className={inputClass}
                value={filter.actor ?? ''}
                onChange={(e) => set({ actor: e.target.value || undefined })}
              >
                <option value="">{t.auditAnyone}</option>
                {(members.data ?? []).map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
              </select>
            </label>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditFilterAction}
              <select
                className={inputClass}
                value={filter.action ?? ''}
                onChange={(e) => set({ action: e.target.value || undefined })}
              >
                <option value="">{t.auditAnyAction}</option>
                {auditGroups.map((g) => (
                  <option key={g} value={g}>
                    {g.slice(0, -1)}
                  </option>
                ))}
              </select>
            </label>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditFilterVia}
              <select
                className={inputClass}
                value={filter.via ?? ''}
                onChange={(e) => set({ via: (e.target.value || undefined) as AuditFilter['via'] })}
              >
                <option value="">{t.auditAnyVia}</option>
                <option value="mcp">{t.apiTokenViaMcp}</option>
                <option value="api_token">{t.auditViaApiToken}</option>
              </select>
            </label>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditFilterToken}
              <input
                type="text"
                className={inputClass}
                maxLength={64}
                spellCheck={false}
                value={filter.token ?? ''}
                onChange={(e) => set({ token: e.target.value || undefined })}
              />
            </label>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditFrom}
              <input
                type="date"
                className={inputClass}
                value={filter.fromDay ?? ''}
                onChange={(e) => set({ fromDay: e.target.value || undefined })}
              />
            </label>
            <label className="text-xs text-[var(--db-text-muted)]">
              {t.auditTo}
              <input
                type="date"
                className={inputClass}
                value={filter.toDay ?? ''}
                onChange={(e) => set({ toDay: e.target.value || undefined })}
              />
            </label>
          </fieldset>

          <div className="mb-3 flex justify-end gap-2">
            <button
              type="button"
              onClick={() => verify.mutate()}
              disabled={verify.isPending}
              className="inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] disabled:opacity-60"
            >
              <ShieldCheck aria-hidden="true" className="h-3.5 w-3.5" />
              {verify.isPending ? t.auditVerifying : t.auditVerify}
            </button>
            <button
              type="button"
              onClick={() => void exportCSV()}
              disabled={exporting}
              className="inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] disabled:opacity-60"
            >
              <Download aria-hidden="true" className="h-3.5 w-3.5" />
              {t.auditExport}
            </button>
          </div>

          {verify.error ? (
            <div
              role="alert"
              className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              {describeError(verify.error) || t.auditVerifyFailed}
            </div>
          ) : null}
          {verdict && verdict.status !== 'broken' ? (
            <output className="mb-3 block rounded-lg border border-[var(--db-border)] px-3 py-2 text-sm">
              {verdict.status === 'pending'
                ? fill(t.auditVerifyPending, {
                    rows: String(verdict.rowsChecked),
                    pending: String(verdict.pendingRows),
                  })
                : fill(t.auditVerifyOk, {
                    rows: String(verdict.rowsChecked),
                    anchors: String(verdict.anchorsChecked),
                  })}
            </output>
          ) : null}
          {verdict?.status === 'broken' && verdict.broken ? (
            <div
              role="alert"
              className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              <p className="font-medium">
                {fill(t.auditVerifyBroken, {
                  seq: String(verdict.broken.seq),
                  id: verdict.broken.id
                    ? fill(t.auditVerifyRowId, { id: String(verdict.broken.id) })
                    : '',
                })}
              </p>
              <p>{reasons[verdict.broken.code] ?? verdict.broken.detail}</p>
            </div>
          ) : null}

          {events.error ? (
            <div
              role="alert"
              className="mb-4 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              {describeError(events.error)}
            </div>
          ) : null}

          {events.isPending ? (
            <output className="block py-2 text-sm text-[var(--db-text-muted)]" aria-busy="true">
              {t.loading}
            </output>
          ) : rows.length === 0 ? (
            <div className="flex flex-col items-center justify-center rounded-xl border border-dashed border-[var(--db-border)] py-10 text-center">
              <ScrollText
                aria-hidden="true"
                className="mb-2 h-6 w-6 text-[var(--db-text-muted)]/60"
              />
              <p className="text-sm text-[var(--db-text-muted)]">{t.auditEmpty}</p>
            </div>
          ) : (
            <div className="max-h-[28rem] overflow-auto rounded-xl border border-[var(--db-border)]">
              <table className="w-full text-left text-xs">
                <thead className="sticky top-0 bg-[var(--db-surface-subtle)]">
                  <tr>
                    <th scope="col" className="px-3 py-2 font-medium">
                      {t.auditWhen}
                    </th>
                    <th scope="col" className="px-3 py-2 font-medium">
                      {t.auditWho}
                    </th>
                    <th scope="col" className="px-3 py-2 font-medium">
                      {t.auditWhat}
                    </th>
                    <th scope="col" className="px-3 py-2 font-medium">
                      {t.auditDetails}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--db-border-subtle)]">
                  {rows.map((e) => (
                    <tr key={e.id}>
                      <td className="whitespace-nowrap px-3 py-1.5 text-[var(--db-text-muted)]">
                        <time dateTime={e.at}>{when.format(new Date(e.at))}</time>
                      </td>
                      <td className="px-3 py-1.5" title={e.actor?.email}>
                        {e.actor?.name ?? t.auditNobody}
                      </td>
                      <td className="px-3 py-1.5 font-mono">{e.action}</td>
                      <td className="px-3 py-1.5 text-[var(--db-text-muted)]" title={e.ip}>
                        {eventSubject(e)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {events.hasNextPage ? (
            <div className="mt-3 flex justify-center">
              <button
                type="button"
                onClick={() => void events.fetchNextPage()}
                disabled={events.isFetchingNextPage}
                className="rounded-md px-3 py-1 text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-surface-hover)]"
              >
                {events.isFetchingNextPage ? t.loading : t.auditMore}
              </button>
            </div>
          ) : null}
          <p className="mt-3 text-xs text-[var(--db-text-muted)]">
            {fill(t.auditShown, { count: rows.length })}
          </p>
        </>
      )}
    </Modal>
  )
}
