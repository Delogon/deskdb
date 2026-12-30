// How other programs reach PostgreSQL, as far as DeskDB knows, and the two
// settings an admin changes most: the switch and the host name.
import { type FormEvent, useEffect, useState } from 'react'
import { Confirm, DocsLink } from '../../../components/pgaccess/shared'
import { Button, Field, TextInput } from '../../../components/ui'
import { useUpdateAdminSettings } from '../../../lib/api/admin'
import type { AppDatabaseList } from '../../../lib/api/pgAccess'
import { fill } from '../../../lib/i18n'
import { usePgText } from '../../../locales/pgaccess'
import { ErrorNote } from '../shared'

export function EndpointCard({
  list,
  onChanged,
}: {
  list: AppDatabaseList
  onChanged: () => void
}) {
  const p = usePgText()
  const update = useUpdateAdminSettings()
  const e = list.endpoint
  const [host, setHost] = useState(e.host ?? '')
  useEffect(() => setHost(e.host ?? ''), [e.host])
  const [asking, setAsking] = useState(false)
  const unchanged = host.trim() === (e.host ?? '')
  const set = (values: Record<string, unknown>) => update.mutate(values, { onSuccess: onChanged })
  const saveHost = (event: FormEvent) => {
    event.preventDefault()
    if (unchanged || update.isPending) return
    set({ 'pgconn.public_host': host.trim() })
  }
  const unavailable = list.available ? null : p[`unavailable_${list.reason ?? 'off'}`]
  return (
    <section
      aria-label={p.endpoint}
      className="max-w-2xl space-y-3 rounded-xl border border-[var(--db-border)] p-4 text-sm"
    >
      <h3 className="font-semibold">{p.endpoint}</h3>
      <ErrorNote error={update.error} onRetry={() => update.variables && set(update.variables)} />
      <dl className="grid gap-x-4 gap-y-1.5 sm:grid-cols-[auto_1fr] [&_dt]:text-[var(--db-text-muted)]">
        <dt>{p.logins}</dt>
        <dd className="flex flex-wrap items-center gap-2">
          {e.enabled ? p.on : p.off}
          <Button
            variant="quiet"
            aria-disabled={update.isPending || undefined}
            onClick={() => {
              if (update.isPending) return
              if (e.enabled) setAsking(true)
              else set({ 'pgconn.enabled': true })
            }}
          >
            {e.enabled ? p.switchOff : p.switchOn}
          </Button>
          {asking && e.enabled ? (
            <div className="w-full">
              <Confirm
                question={fill(p.switchOffConfirm, { count: e.logins })}
                pending={update.isPending}
                onYes={() => {
                  setAsking(false)
                  set({ 'pgconn.enabled': false })
                }}
                onNo={() => setAsking(false)}
              />
            </div>
          ) : null}
        </dd>
        <dt>{p.address}</dt>
        <dd className="break-all">
          <code>{e.host ? `${e.host}:${e.port}` : `localhost:${e.port}`}</code>
          {e.host ? null : <span className="block text-xs">{p.hostUnset}</span>}
        </dd>
        <dt>{p.port}</dt>
        <dd>{e.portPublished ? p.portPublished : p.portUnknown}</dd>
        <dt>{p.tlsLabel}</dt>
        <dd className={e.tls ? '' : 'text-[var(--db-danger)]'}>
          {e.tls ? fill(p.tlsOn, { version: e.tlsMinVersion ?? 'TLS 1.3' }) : p.tlsOff}
        </dd>
        <dt>{p.sslMode}</dt>
        <dd>
          <code>{e.sslMode}</code>
        </dd>
        <dt>{p.ca}</dt>
        <dd>
          {e.caAvailable ? (
            <a
              href="/api/v1/postgres/ca"
              download="deskdb-ca.crt"
              className="text-[var(--db-accent)] underline"
            >
              {p.caDownload}
            </a>
          ) : (
            p.caNone
          )}
        </dd>
      </dl>
      {unavailable && list.reason !== 'off' ? (
        <p role="status" className="text-[var(--db-danger)]">
          {unavailable}
        </p>
      ) : null}
      <form onSubmit={saveHost} className="flex flex-wrap items-end gap-2">
        <div className="min-w-56 flex-1">
          <Field label={p.hostLabel}>
            <TextInput value={host} maxLength={253} onChange={(ev) => setHost(ev.target.value)} />
          </Field>
        </div>
        <Button type="submit" variant="quiet" aria-disabled={update.isPending || unchanged}>
          {p.hostSave}
        </Button>
      </form>
      <p className="text-xs">
        <DocsLink anchor="#turn-it-on-compose">{p.setupDocs}</DocsLink>
      </p>
    </section>
  )
}
