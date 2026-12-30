// Administration, App databases: the endpoint, and the databases of other
// programs (docs/POSTGRES.md). The server admits instance admins only, and
// asks for a recent sign-in where a step gives or takes away access.
import { type FormEvent, useState } from 'react'
import { Modal } from '../../../components/Modal'
import { SecretView } from '../../../components/pgaccess/SecretView'
import { Badge, Confirm, DocsLink } from '../../../components/pgaccess/shared'
import { Button, Field, TextInput } from '../../../components/ui'
import {
  type AppDatabase,
  type AppDatabaseList,
  useAppDatabases,
  useChangeAppDatabase,
  useCreateAppDatabase,
  useRotateAppDatabase,
} from '../../../lib/api/pgAccess'
import { fill, useI18n } from '../../../lib/i18n'
import { usePgText } from '../../../locales/pgaccess'
import { ErrorNote, formatBytes } from '../shared'
import { EndpointCard } from './EndpointCard'

const MB = 1024 * 1024

/** A size limit typed in megabytes as bytes; 0 (none) when blank or not a number above 0. */
function limitBytes(text: string): number {
  const n = Number(text.trim())
  return text.trim() !== '' && Number.isFinite(n) && n > 0 ? Math.round(n * MB) : 0
}

export function DropDialog({
  database,
  pending,
  error,
  onDrop,
  onRetry,
  onClose,
}: {
  database: AppDatabase
  pending: boolean
  error: unknown
  onDrop: (confirmDatabase: string) => void
  onRetry: () => void
  onClose: () => void
}) {
  const p = usePgText()
  const { t } = useI18n()
  const [typed, setTyped] = useState('')
  const matches = typed === database.database
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (matches) onDrop(typed)
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={fill(p.dropTitle, { name: database.database })}
      closeLabel={t.close}
    >
      {/* Outside the form: the sign-in confirmation has a form of its own. */}
      <ErrorNote error={error} onRetry={onRetry} />
      <form onSubmit={submit} className="space-y-3 text-sm">
        <p className="text-[var(--db-danger)]">{p.dropWarning}</p>
        <Field label={fill(p.dropType, { name: database.database })}>
          <TextInput
            value={typed}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setTyped(e.target.value)}
          />
        </Field>
        <div className="flex justify-end gap-2">
          <Button variant="quiet" onClick={onClose}>
            {p.cancel}
          </Button>
          <Button type="submit" variant="danger" disabled={!matches || pending}>
            {p.dropSubmit}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

function LimitsForm({
  database,
  pending,
  onSave,
  onCancel,
}: {
  database: AppDatabase
  pending: boolean
  onSave: (body: { sizeLimitBytes: number; connectionLimit: number }) => void
  onCancel: () => void
}) {
  const p = usePgText()
  const [size, setSize] = useState(
    database.sizeLimitBytes ? String(Math.round(database.sizeLimitBytes / MB)) : '',
  )
  const [connections, setConnections] = useState(String(database.connectionLimit))
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        onSave({ sizeLimitBytes: limitBytes(size), connectionLimit: Number(connections) })
      }}
      className="mt-2 flex flex-wrap items-end gap-2 border-t border-[var(--db-border-subtle)] pt-2"
    >
      <Field label={p.sizeLimit} hint={p.sizeLimitHint}>
        <TextInput type="number" min={1} value={size} onChange={(e) => setSize(e.target.value)} />
      </Field>
      <Field label={p.connLimit}>
        <TextInput
          type="number"
          min={1}
          max={100}
          required
          value={connections}
          onChange={(e) => setConnections(e.target.value)}
        />
      </Field>
      <Button type="submit" disabled={pending}>
        {p.save}
      </Button>
      <Button variant="quiet" onClick={onCancel}>
        {p.cancel}
      </Button>
    </form>
  )
}

function Size({ database: d }: { database: AppDatabase }) {
  const p = usePgText()
  const { locale } = useI18n()
  if (!d.measuredAt) return <>{p.notMeasured}</>
  const size = formatBytes(d.sizeBytes, locale)
  if (!d.sizeLimitBytes) return <>{fill(p.sizeNoLimit, { size })}</>
  const text = fill(p.sizeOf, { size, limit: formatBytes(d.sizeLimitBytes, locale) })
  return (
    <>
      {text}
      <meter
        aria-label={`${p.size}: ${d.database}`}
        className="ml-2 h-2 w-24 align-middle"
        min={0}
        max={d.sizeLimitBytes}
        high={d.sizeLimitBytes * 0.9}
        value={Math.min(d.sizeBytes, d.sizeLimitBytes)}
      >
        {text}
      </meter>
    </>
  )
}

function Row({
  database: d,
  busy,
  onRotate,
  onDisable,
  onRestore,
  onDrop,
  onLimits,
}: {
  database: AppDatabase
  busy: boolean
  onRotate: () => void
  onDisable: () => void
  onRestore: () => void
  onDrop: () => void
  onLimits: (body: { sizeLimitBytes: number; connectionLimit: number }) => void
}) {
  const p = usePgText()
  const { locale } = useI18n()
  const [editing, setEditing] = useState(false)
  const [asking, setAsking] = useState(false)
  const date = (iso: string) =>
    new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
      new Date(iso),
    )
  const gone = d.state === 'dropping'
  const deleting = d.state === 'to_be_deleted'
  return (
    <li className="rounded-lg border border-[var(--db-border)] p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="font-semibold break-all">{d.database}</h4>
        <Badge tone={d.state === 'active' ? 'good' : d.state === 'pending' ? 'quiet' : 'bad'}>
          {p[`appState_${d.state}`]}
        </Badge>
      </div>
      {d.note ? <p className="text-xs break-words">{d.note}</p> : null}
      {d.deleteAfter ? (
        <p className="mt-1 text-xs">{fill(p.deleteAfter, { date: date(d.deleteAfter) })}</p>
      ) : null}
      {d.needsPassword ? <p className="mt-1 text-xs">{p.needsPassword}</p> : null}
      {d.readOnly ? (
        <p className="mt-1 text-xs text-[var(--db-danger)]">{p[`readOnly_${d.readOnly}`]}</p>
      ) : null}
      {d.error ? <p className="mt-1 text-xs text-[var(--db-danger)]">{d.error}</p> : null}
      <dl className="mt-1.5 grid grid-cols-[auto_1fr] gap-x-3 text-xs [&_dt]:text-[var(--db-text-muted)]">
        <dt>{p.user}</dt>
        <dd className="break-all">
          <code>{d.role}</code>
        </dd>
        <dt>{p.size}</dt>
        <dd>
          <Size database={d} />
        </dd>
        <dt>{p.connections}</dt>
        <dd>{fill(p.upTo, { count: d.connectionLimit })}</dd>
        <dt>{p.lastSeen}</dt>
        <dd>{d.lastSeenAt ? date(d.lastSeenAt) : p.never}</dd>
        <dt>{p.created}</dt>
        <dd>{date(d.createdAt)}</dd>
      </dl>
      {gone ? null : (
        <fieldset
          aria-label={fill(p.actionsFor, { name: d.database })}
          className="mt-2 flex flex-wrap gap-2"
        >
          {deleting ? null : (
            <>
              <Button variant="quiet" disabled={busy} onClick={onRotate}>
                {p.rotate}
              </Button>
              <Button variant="quiet" aria-expanded={editing} onClick={() => setEditing(!editing)}>
                {p.limits}
              </Button>
            </>
          )}
          {deleting || d.state === 'disabled' || d.state === 'failed' ? (
            <Button variant="quiet" disabled={busy} onClick={onRestore}>
              {p.restore}
            </Button>
          ) : null}
          {deleting ? null : (
            <Button variant="quiet" disabled={busy} onClick={() => setAsking(true)}>
              {p.disable}
            </Button>
          )}
          {/* Restoring from a backup (PC05) belongs here. */}
          <Button variant="danger" disabled={busy} onClick={onDrop}>
            {p.drop}
          </Button>
        </fieldset>
      )}
      {asking ? (
        <Confirm
          question={fill(p.disableConfirm, { name: d.database })}
          pending={busy}
          onYes={() => {
            setAsking(false)
            onDisable()
          }}
          onNo={() => setAsking(false)}
        />
      ) : null}
      {editing && !deleting && !gone ? (
        <LimitsForm
          database={d}
          pending={busy}
          onSave={(body) => {
            setEditing(false)
            onLimits(body)
          }}
          onCancel={() => setEditing(false)}
        />
      ) : null}
    </li>
  )
}

function CreateForm({
  pending,
  onCreate,
}: {
  pending: boolean
  onCreate: (body: { name: string; note?: string; sizeLimitBytes?: number }) => void
}) {
  const p = usePgText()
  const [name, setName] = useState('')
  const [note, setNote] = useState('')
  const [size, setSize] = useState('')
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        onCreate({
          name,
          note: note.trim() || undefined,
          sizeLimitBytes: limitBytes(size) || undefined,
        })
      }}
      className="space-y-2.5 rounded-lg bg-[var(--db-surface-subtle)] p-3"
    >
      <h4 className="font-semibold">{p.databasesNew}</h4>
      <Field label={p.dbName} hint={p.dbNameHint}>
        <TextInput
          value={name}
          required
          maxLength={41}
          pattern="[a-z][a-z0-9_]*"
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <Field label={p.note}>
        <TextInput value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} />
      </Field>
      <Field label={p.sizeLimit} hint={p.sizeLimitHint}>
        <TextInput type="number" min={1} value={size} onChange={(e) => setSize(e.target.value)} />
      </Field>
      <Button type="submit" disabled={pending || !name}>
        {p.dbCreate}
      </Button>
    </form>
  )
}

function Databases({ list }: { list: AppDatabaseList }) {
  const p = usePgText()
  const create = useCreateAppDatabase()
  const rotate = useRotateAppDatabase()
  const change = useChangeAppDatabase()
  const [dropping, setDropping] = useState<AppDatabase | null>(null)

  // The password lives in the mutation's answer and nowhere else; reset() drops it.
  const secret = create.data ?? rotate.data
  if (secret) {
    return (
      <div className="max-w-2xl">
        <h3 className="mb-2 font-semibold break-all">{secret.database.database}</h3>
        <SecretView
          url={secret.connectionUrl}
          password={secret.password}
          onDone={() => {
            create.reset()
            rotate.reset()
          }}
        />
      </div>
    )
  }

  const busy = create.isPending || rotate.isPending || change.isPending
  const retryChange = () => change.variables && change.mutate(change.variables)
  const full = list.max > 0 && list.databases.length >= list.max
  return (
    <section aria-label={p.databases} className="max-w-2xl space-y-3">
      <h3 className="font-semibold">
        {p.databases}
        {list.max > 0 ? (
          <span className="ml-2 text-xs font-normal text-[var(--db-text-muted)]">
            {fill(p.databasesCount, { count: list.databases.length, max: list.max })}
          </span>
        ) : null}
      </h3>
      <ErrorNote
        error={create.error}
        onRetry={() => create.variables && create.mutate(create.variables)}
      />
      <ErrorNote
        error={rotate.error}
        onRetry={() => rotate.variables && rotate.mutate(rotate.variables)}
      />
      {dropping ? null : <ErrorNote error={change.error} onRetry={retryChange} />}
      {list.databases.length === 0 ? (
        <p className="text-xs text-[var(--db-text-muted)]">{p.databasesNone}</p>
      ) : (
        <ul className="space-y-2">
          {list.databases.map((d) => (
            <Row
              key={d.id}
              database={d}
              busy={busy}
              onRotate={() => rotate.mutate(d.id)}
              onDisable={() => change.mutate({ kind: 'disable', id: d.id })}
              onRestore={() => change.mutate({ kind: 'restore', id: d.id })}
              onDrop={() => {
                change.reset()
                setDropping(d)
              }}
              onLimits={(body) => change.mutate({ kind: 'update', id: d.id, body })}
            />
          ))}
        </ul>
      )}
      {list.available && !full ? (
        <CreateForm pending={busy} onCreate={(body) => create.mutate(body)} />
      ) : null}
      {dropping ? (
        <DropDialog
          database={dropping}
          pending={change.isPending}
          error={change.error}
          onRetry={retryChange}
          onDrop={(confirmDatabase) =>
            change.mutate(
              { kind: 'drop', id: dropping.id, confirmDatabase },
              { onSuccess: () => setDropping(null) },
            )
          }
          onClose={() => {
            change.reset()
            setDropping(null)
          }}
        />
      ) : null}
    </section>
  )
}

export function AppDatabasesPage() {
  const p = usePgText()
  const { t } = useI18n()
  const query = useAppDatabases()
  const list = query.data
  return (
    <div className="space-y-5 text-sm">
      <p className="max-w-2xl">
        {p.adminIntro} <DocsLink anchor="#app-databases">{p.adminNotBackedUp}</DocsLink>
      </p>
      <ErrorNote error={query.error} />
      {query.isPending ? <p role="status">{t.loading}</p> : null}
      {list ? (
        <>
          {!list.available ? (
            <p role="status" className="max-w-2xl rounded-lg bg-[var(--db-surface-muted)] p-3">
              {p[`unavailable_${list.reason ?? 'off'}`]}
            </p>
          ) : null}
          <EndpointCard
            key={list.endpoint.host ?? ''}
            list={list}
            onChanged={() => void query.refetch()}
          />
          {list.extensions.length ? (
            <details className="max-w-2xl">
              <summary className="cursor-pointer">{p.extensions}</summary>
              <p className="mt-1 text-xs break-words">
                {list.extensions.map((e) => e.name).join(', ')}
              </p>
            </details>
          ) : null}
          <Databases list={list} />
        </>
      ) : null}
    </div>
  )
}
