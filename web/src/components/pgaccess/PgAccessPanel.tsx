// The read connections to one base: the member's own, or every member's for a
// workspace owner. The server checks every step again.
import { type FormEvent, useEffect, useState } from 'react'
import { describe as describeError, needsReauthentication } from '../../lib/api/errors'
import {
  isSettling,
  type PgConnection,
  type PgConnections,
  useCreatePgConnection,
  usePgConnections,
  usePgLayout,
  useRevokePgConnection,
  useRotatePgConnection,
} from '../../lib/api/pgAccess'
import { useSession } from '../../lib/api/queries'
import { fill, useI18n } from '../../lib/i18n'
import { useKeptFocus } from '../../lib/useKeptFocus'
import { type PgMessages, usePgText } from '../../locales/pgaccess'
import { ReauthPrompt } from '../ReauthPrompt'
import { Button, Field, Select, TextInput } from '../ui'
import { SecretView } from './SecretView'
import { Badge, Confirm, DocsLink } from './shared'

/** The expiries offered, in days; 0 is never. */
const EXPIRY_DAYS = [0, 30, 90, 365] as const

function ErrorText({ error }: { error: unknown }) {
  if (!error) return null
  return (
    <p role="alert" className="text-xs text-[var(--db-danger)]">
      {describeError(error)}
    </p>
  )
}

function reasonText(p: PgMessages, reason: string | undefined): string {
  const key = `reason_${reason}` as keyof PgMessages
  return reason && key in p ? p[key] : p.reason_other
}

function Layout({ connection }: { connection: PgConnection }) {
  const p = usePgText()
  const { t } = useI18n()
  const layout = usePgLayout(connection.id, Boolean(connection.updating))
  if (layout.error) return <ErrorText error={layout.error} />
  if (!layout.data) {
    return (
      <p role="status" className="text-xs">
        {t.loading}
      </p>
    )
  }
  const { views, leftOut, personalLeftOut } = layout.data
  return (
    <div className="mt-2 space-y-2 border-t border-[var(--db-border-subtle)] pt-2 text-xs">
      <h5 className="font-semibold">{p.views}</h5>
      {views?.length ? (
        <ul className="space-y-1">
          {views.map((v) => (
            <li key={v.view}>
              <details>
                <summary className="cursor-pointer break-all">
                  <code>{v.view}</code>
                </summary>
                <div className="overflow-x-auto">
                  <table className="mt-1 w-full text-left">
                    <thead>
                      <tr className="text-[var(--db-text-muted)]">
                        <th className="pr-3 font-medium">{p.column}</th>
                        <th className="pr-3 font-medium">{p.field}</th>
                        <th className="font-medium">{p.type}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {v.columns?.map((c) => (
                        <tr key={c.column}>
                          <td className="pr-3 break-all">
                            <code>{c.column}</code>
                          </td>
                          <td className="pr-3 break-words">{c.field}</td>
                          <td>{c.type}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </details>
            </li>
          ))}
        </ul>
      ) : (
        <p>{p.noViews}</p>
      )}
      {leftOut?.length ? (
        <>
          <h5 className="font-semibold">{p.leftOut}</h5>
          <ul className="list-disc pl-4">
            {leftOut.map((g) => (
              <li key={`${g.table}\u0000${g.field}`} className="break-words">
                {g.table} › {g.field}: {p[`gap_${g.reason}`]}
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {personalLeftOut > 0 ? <p>{fill(p.personalLeftOut, { count: personalLeftOut })}</p> : null}
    </div>
  )
}

function Connection({
  connection: c,
  own,
  seesAll,
  canRotate,
  busy,
  onRotate,
  onRevoke,
}: {
  connection: PgConnection
  own: boolean
  seesAll: boolean
  canRotate: boolean
  busy: boolean
  onRotate: () => void
  onRevoke: () => void
}) {
  const p = usePgText()
  const { locale } = useI18n()
  const [asking, setAsking] = useState<'rotate' | 'revoke' | null>(null)
  const [details, setDetails] = useState(false)
  const date = (iso: string) =>
    new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
      new Date(iso),
    )
  const state = c.updating && c.state === 'active' ? 'updating' : c.state
  return (
    <li className="rounded-lg border border-[var(--db-border)] p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="min-w-0 text-sm font-semibold break-words">{c.name}</h4>
        <Badge tone={state === 'active' ? 'good' : isSettling(c) ? 'quiet' : 'bad'}>
          {p[`state_${state}`]}
        </Badge>
        {c.personalData ? <Badge tone="bad">{p.personalFlag}</Badge> : null}
      </div>
      {c.state === 'disabled' ? (
        <p className="mt-1 text-xs text-[var(--db-danger)]">{reasonText(p, c.reason)}</p>
      ) : null}
      {state === 'updating' ? (
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{p.updatingHint}</p>
      ) : null}
      <dl className="mt-1.5 grid grid-cols-[auto_1fr] gap-x-3 text-xs">
        {seesAll ? (
          <>
            <dt className="text-[var(--db-text-muted)]">{p.owner}</dt>
            <dd className="break-words">{own ? p.you : c.userName}</dd>
          </>
        ) : null}
        <dt className="text-[var(--db-text-muted)]">{p.created}</dt>
        <dd>{date(c.createdAt)}</dd>
        <dt className="text-[var(--db-text-muted)]">{p.lastSeen}</dt>
        <dd>{c.lastSeenAt ? date(c.lastSeenAt) : p.never}</dd>
        <dt className="text-[var(--db-text-muted)]">{p.expires}</dt>
        <dd>{c.expiresAt ? date(c.expiresAt) : p.noExpiry}</dd>
      </dl>
      <div className="mt-2 flex flex-wrap gap-2">
        <Button variant="quiet" aria-expanded={details} onClick={() => setDetails(!details)}>
          {details ? p.hideDetails : p.details}
        </Button>
        {own && canRotate && c.reason !== 'expired' && c.state !== 'dropping' ? (
          <Button
            variant="quiet"
            aria-disabled={busy || undefined}
            onClick={() => {
              if (!busy) setAsking('rotate')
            }}
          >
            {p.rotate}
          </Button>
        ) : null}
        {c.state !== 'dropping' ? (
          <Button
            variant="quiet"
            aria-disabled={busy || undefined}
            onClick={() => {
              if (!busy) setAsking('revoke')
            }}
          >
            {p.revoke}
          </Button>
        ) : null}
      </div>
      {asking ? (
        <Confirm
          question={fill(asking === 'rotate' ? p.rotateConfirm : p.revokeConfirm, {
            name: c.name,
          })}
          pending={busy}
          onYes={() => {
            setAsking(null)
            if (asking === 'rotate') onRotate()
            else onRevoke()
          }}
          onNo={() => setAsking(null)}
        />
      ) : null}
      {details ? <Layout connection={c} /> : null}
    </li>
  )
}

function CreateForm({
  list,
  pending,
  onCreate,
}: {
  list: PgConnections
  pending: boolean
  onCreate: (body: { name: string; expiresAt?: string; personalData?: boolean }) => void
}) {
  const p = usePgText()
  const [name, setName] = useState('')
  const [days, setDays] = useState(0)
  const [personal, setPersonal] = useState(false)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (pending || !name.trim()) return
    onCreate({
      name: name.trim(),
      expiresAt: days ? new Date(Date.now() + days * 86_400_000).toISOString() : undefined,
      personalData: personal || undefined,
    })
  }
  return (
    <form onSubmit={submit} className="space-y-2.5 rounded-lg bg-[var(--db-surface-subtle)] p-3">
      <h4 className="text-sm font-semibold">{p.create}</h4>
      <Field label={p.name} hint={p.nameHint}>
        <TextInput
          value={name}
          maxLength={100}
          required
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <Field label={p.expiry}>
        <Select value={days} onChange={(e) => setDays(Number(e.target.value))}>
          {EXPIRY_DAYS.map((d) => (
            <option key={d} value={d}>
              {d === 0
                ? p.expiryNever
                : d === 365
                  ? p.expiryYear
                  : fill(p.expiryDays, { count: d })}
            </option>
          ))}
        </Select>
      </Field>
      {list.mayIncludePersonalData ? (
        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            className="mt-1"
            checked={personal}
            onChange={(e) => setPersonal(e.target.checked)}
          />
          <span>
            {p.personal}
            <span className="block text-xs text-[var(--db-text-muted)]">{p.personalHint}</span>
          </span>
        </label>
      ) : null}
      <Button type="submit" disabled={!name.trim()} aria-disabled={pending || undefined}>
        {p.submit}
      </Button>
    </form>
  )
}

export function PgAccessPanel({
  baseId,
  onSecret,
}: {
  baseId: string
  /** Says whether a password is on the screen, which closing would lose. */
  onSecret?: (shown: boolean) => void
}) {
  const p = usePgText()
  const { t } = useI18n()
  const { session } = useSession()
  const query = usePgConnections(baseId)
  const create = useCreatePgConnection(baseId)
  const rotate = useRotatePgConnection(baseId)
  const revoke = useRevokePgConnection(baseId)
  const list = query.data

  // The password lives in the mutation's answer and nowhere else; reset() drops it.
  const secret = create.data ?? rotate.data
  const shown = Boolean(secret)
  useEffect(() => onSecret?.(shown), [shown, onSecret])
  const keep = useKeptFocus()

  const reauth = needsReauthentication(create.error)
    ? create
    : needsReauthentication(rotate.error)
      ? rotate
      : null
  const busy = create.isPending || rotate.isPending || revoke.isPending
  const connections = list?.connections ?? []

  const panel = secret ? (
    <SecretView
      url={secret.url}
      password={secret.password}
      onDone={() => {
        create.reset()
        rotate.reset()
      }}
    />
  ) : (
    <div className="space-y-3">
      <p>{p.intro}</p>
      <p className="text-xs">
        <DocsLink anchor="#read-connections">{p.docs}</DocsLink>
      </p>
      <ErrorText error={query.error} />
      {query.isPending ? <p role="status">{t.loading}</p> : null}
      {list && !list.available ? (
        <div
          role="status"
          className="rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-muted)] p-3"
        >
          <p>{p[`unavailable_${list.unavailableReason ?? 'off'}`]}</p>
          {connections.length ? <p>{p.unavailableKeep}</p> : null}
          <p className="text-xs">
            <DocsLink anchor="#turn-it-on-compose">{p.setupDocs}</DocsLink>
          </p>
        </div>
      ) : null}
      {list?.available && !list.publicHost ? (
        <p className="text-xs text-[var(--db-text-muted)]">{p.localhostWarning}</p>
      ) : null}
      {reauth ? (
        <ReauthPrompt
          onDone={() => {
            if (reauth === create && create.variables) create.mutate(create.variables)
            else if (rotate.variables) rotate.mutate(rotate.variables)
          }}
          onCancel={() => reauth.reset()}
        />
      ) : (
        <>
          <ErrorText error={create.error ?? rotate.error} />
          <ErrorText error={revoke.error} />
        </>
      )}
      {list ? (
        <section aria-label={list.seesAll ? p.all : p.yours} className="space-y-2">
          <h3 className="text-sm font-semibold">{list.seesAll ? p.all : p.yours}</h3>
          {connections.length === 0 ? (
            <p className="text-xs text-[var(--db-text-muted)]">{p.none}</p>
          ) : (
            <ul className="space-y-2">
              {connections.map((c) => (
                <Connection
                  key={c.id}
                  connection={c}
                  own={c.userId === session?.user.id}
                  seesAll={list.seesAll}
                  canRotate={list.available}
                  busy={busy}
                  onRotate={() => rotate.mutate(c.id)}
                  onRevoke={() => revoke.mutate(c.id)}
                />
              ))}
            </ul>
          )}
        </section>
      ) : null}
      {list?.available ? (
        <CreateForm list={list} pending={busy} onCreate={(body) => create.mutate(body)} />
      ) : null}
    </div>
  )
  return (
    <div ref={keep} tabIndex={-1} className="text-sm">
      {panel}
    </div>
  )
}
