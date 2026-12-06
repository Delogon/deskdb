import { useQueryClient } from '@tanstack/react-query'
import { Camera, GitFork, RotateCcw, Trash2 } from 'lucide-react'
import { type FormEvent, useEffect, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useSession } from '../lib/api/queries'
import {
  isActiveRun,
  type SnapshotInfo,
  type SnapshotRun,
  useDeleteSnapshot,
  useForkSnapshot,
  useRestoreSnapshot,
  useSaveSnapshotSettings,
  useSnapshotRuns,
  useSnapshotSettings,
  useSnapshots,
  useTakeSnapshot,
} from '../lib/api/snapshots'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

const field =
  'min-h-9 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-sm text-[var(--db-text)]'
const primaryButton =
  'inline-flex min-h-9 items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 text-sm font-medium text-white disabled:opacity-40 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const plainButton =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] disabled:opacity-40 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/** A size as a person reads it. */
export function formatBytes(n: number, locale = 'en'): string {
  if (n < 1024) return `${new Intl.NumberFormat(locale).format(n)} B`
  const units = ['KiB', 'MiB', 'GiB', 'TiB']
  let value = n / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  const number = new Intl.NumberFormat(locale, {
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  })
  return `${number.format(value)} ${units[unit]}`
}

function kindLabel(kind: string, t: Messages): string {
  switch (kind) {
    case 'daily':
      return t.snapshotKindDaily
    case 'pre_restore':
      return t.snapshotKindPreRestore
    case 'safety': // M6-A02
      return t.snapshotKindSafety
    default:
      return t.snapshotKindManual
  }
}

function runLabel(run: SnapshotRun, t: Messages): string {
  switch (run.op) {
    case 'restore':
      return t.snapshotRunRestore
    case 'fork':
      return t.snapshotRunFork
    default:
      return t.snapshotRunTake
  }
}

type Pending = { kind: 'restore' | 'delete' | 'fork'; snapshot: SnapshotInfo } | null

export function SnapshotsModal({
  open,
  onClose,
  baseId,
  baseName,
  workspaceId,
  onOpenBase,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  baseName: string
  workspaceId: string
  /** Opens a base, as the new base of a fork. */
  onOpenBase?: (baseId: string) => void
}) {
  const { t, locale } = useI18n()
  const queryClient = useQueryClient()
  const { session } = useSession()
  const snapshots = useSnapshots(baseId, open)
  const runs = useSnapshotRuns(baseId, open)
  const settings = useSnapshotSettings(baseId, open)
  const take = useTakeSnapshot(baseId)
  const restore = useRestoreSnapshot(baseId)
  const fork = useForkSnapshot(baseId)
  const remove = useDeleteSnapshot(baseId)
  const save = useSaveSnapshotSettings(baseId)

  const [name, setName] = useState('')
  const [pending, setPending] = useState<Pending>(null)
  const [forkName, setForkName] = useState('')
  const [forkWorkspace, setForkWorkspace] = useState(workspaceId)
  const [daily, setDaily] = useState(false)
  const [retention, setRetention] = useState(7)
  const [saved, setSaved] = useState(false)

  useEffect(() => {
    if (settings.data) {
      setDaily(settings.data.daily)
      setRetention(settings.data.retention)
    }
  }, [settings.data])

  // After a restore the base's tables, views and records changed under every
  // open page: load them again once a restore this dialog saw running is done.
  const seenActive = useRef(new Set<string>())
  useEffect(() => {
    for (const run of runs.data ?? []) {
      if (isActiveRun(run)) seenActive.current.add(run.id)
      else if (run.op === 'restore' && run.state === 'done' && seenActive.current.delete(run.id)) {
        void queryClient.invalidateQueries()
      }
    }
  }, [runs.data, queryClient])

  const active = (runs.data ?? []).filter(isActiveRun)
  const recent = (runs.data ?? []).slice(0, 3)
  const busy = active.length > 0
  const error =
    snapshots.error ?? take.error ?? restore.error ?? fork.error ?? remove.error ?? save.error
  const writable = (session?.workspaces ?? []).filter((w) =>
    ['owner', 'admin', 'editor'].includes(w.role),
  )

  const submitTake = (event: FormEvent) => {
    event.preventDefault()
    if (!name.trim()) return
    take.mutate(name.trim(), { onSuccess: () => setName('') })
  }
  const confirm = () => {
    if (!pending) return
    const { kind, snapshot } = pending
    const done = () => setPending(null)
    if (kind === 'restore') restore.mutate(snapshot.id, { onSuccess: done })
    else if (kind === 'delete') remove.mutate(snapshot.id, { onSuccess: done })
    else
      fork.mutate(
        { snapshotId: snapshot.id, workspaceId: forkWorkspace, name: forkName.trim() },
        { onSuccess: done },
      )
  }
  const ask = (kind: 'restore' | 'delete' | 'fork', snapshot: SnapshotInfo) => {
    setForkName(`${baseName} (${snapshot.name})`)
    setForkWorkspace(workspaceId)
    setPending({ kind, snapshot })
  }
  const safetyName = (run: SnapshotRun) =>
    snapshots.data?.find((s) => s.id === run.safetySnapshotId)?.name

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={fill(t.snapshotAction, { name: baseName })}
      closeLabel={t.close}
      maxWidthClass="max-w-3xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.snapshotsSubtitle}</p>

      {error ? (
        <div
          role="alert"
          className="mb-3 rounded-md border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(error)}
        </div>
      ) : null}

      <form onSubmit={submitTake} className="mb-4 flex flex-wrap items-end gap-2">
        <label className="flex min-w-48 flex-1 flex-col gap-1 text-sm">
          {t.snapshotName}
          <input
            className={field}
            value={name}
            maxLength={120}
            onChange={(event) => setName(event.target.value)}
          />
        </label>
        <button type="submit" className={primaryButton} disabled={!name.trim() || take.isPending}>
          <Camera size={16} aria-hidden="true" />
          {t.snapshotTake}
        </button>
      </form>

      {recent.length > 0 ? (
        <ul className="mb-4 space-y-2" aria-live="polite">
          {recent.map((run) => (
            <li
              key={run.id}
              className="rounded-md border border-[var(--db-border-subtle)] px-3 py-2 text-sm"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium">{runLabel(run, t)}</span>
                <span className="text-[var(--db-text-muted)]">
                  {run.state === 'failed'
                    ? fill(t.snapshotRunFailed, { error: run.error ?? '' })
                    : run.state === 'done'
                      ? t.snapshotRunDone
                      : `${run.phase} ${run.percent}%`}
                </span>
              </div>
              {isActiveRun(run) ? (
                <progress
                  className="mt-2 h-2 w-full"
                  max={100}
                  value={run.percent}
                  aria-label={runLabel(run, t)}
                />
              ) : null}
              {run.state === 'done' && run.op === 'restore' && safetyName(run) ? (
                <p className="mt-1 text-[var(--db-text-muted)]">
                  {fill(t.snapshotRunUndo, { name: safetyName(run) ?? '' })}
                </p>
              ) : null}
              {run.state === 'done' && run.op === 'fork' && run.resultBaseId && onOpenBase ? (
                <button
                  type="button"
                  className={plainButton}
                  onClick={() => run.resultBaseId && onOpenBase(run.resultBaseId)}
                >
                  {t.snapshotRunOpenFork}
                </button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}

      {snapshots.data && snapshots.data.length === 0 ? (
        <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.snapshotNone}</p>
      ) : null}
      {snapshots.data && snapshots.data.length > 0 ? (
        <table className="mb-4 w-full text-left text-sm">
          <thead className="text-xs text-[var(--db-text-muted)]">
            <tr>
              <th className="py-1 pr-2 font-medium">{t.snapshotName}</th>
              <th className="py-1 pr-2 font-medium">{t.snapshotSize}</th>
              <th className="py-1 pr-2 font-medium">{t.snapshotBy}</th>
              <th className="py-1 font-medium">
                <span className="sr-only">{t.snapshots}</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {snapshots.data.map((snapshot) => (
              <tr key={snapshot.id} className="border-t border-[var(--db-border-subtle)]">
                <td className="py-2 pr-2">
                  <div className="font-medium">{snapshot.name}</div>
                  <div className="text-xs text-[var(--db-text-muted)]">
                    {kindLabel(snapshot.kind, t)} ·{' '}
                    {new Date(snapshot.createdAt).toLocaleString(locale)}
                    {snapshot.state === 'failed' ? ` · ${t.snapshotFailed}` : null}
                    {snapshot.state === 'pending' ? ` · ${t.snapshotPending}` : null}
                  </div>
                </td>
                <td className="py-2 pr-2 tabular-nums">
                  {formatBytes(snapshot.sizeBytes, locale)}
                </td>
                <td className="py-2 pr-2">{snapshot.authorName || t.snapshotAutomatic}</td>
                <td className="py-2 text-right">
                  {snapshot.state === 'ready' ? (
                    <>
                      <button
                        type="button"
                        className={plainButton}
                        disabled={busy}
                        onClick={() => ask('restore', snapshot)}
                      >
                        <RotateCcw size={14} aria-hidden="true" />
                        {t.snapshotRestore}
                      </button>
                      <button
                        type="button"
                        className={plainButton}
                        disabled={busy}
                        onClick={() => ask('fork', snapshot)}
                      >
                        <GitFork size={14} aria-hidden="true" />
                        {t.snapshotFork}
                      </button>
                    </>
                  ) : null}
                  {snapshot.state !== 'pending' ? (
                    <button
                      type="button"
                      className={plainButton}
                      disabled={busy}
                      aria-label={`${t.snapshotDelete}: ${snapshot.name}`}
                      onClick={() => ask('delete', snapshot)}
                    >
                      <Trash2 size={14} aria-hidden="true" />
                      {t.snapshotDelete}
                    </button>
                  ) : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : null}

      {pending ? (
        <section
          aria-label={t.snapshots}
          className="mb-4 rounded-md border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3 text-sm"
        >
          {pending.kind === 'restore' ? (
            <p>{fill(t.snapshotRestoreConfirm, { name: pending.snapshot.name })}</p>
          ) : null}
          {pending.kind === 'delete' ? (
            <p>{fill(t.snapshotDeleteConfirm, { name: pending.snapshot.name })}</p>
          ) : null}
          {pending.kind === 'fork' ? (
            <div className="flex flex-wrap items-end gap-2">
              <p className="w-full font-medium">
                {fill(t.snapshotForkTitle, { name: pending.snapshot.name })}
              </p>
              <label className="flex min-w-48 flex-1 flex-col gap-1">
                {t.snapshotForkName}
                <input
                  className={field}
                  value={forkName}
                  maxLength={120}
                  onChange={(event) => setForkName(event.target.value)}
                />
              </label>
              <label className="flex flex-col gap-1">
                {t.snapshotForkWorkspace}
                <select
                  className={field}
                  value={forkWorkspace}
                  onChange={(event) => setForkWorkspace(event.target.value)}
                >
                  {writable.map((w) => (
                    <option key={w.id} value={w.id}>
                      {w.name}
                    </option>
                  ))}
                </select>
              </label>
            </div>
          ) : null}
          <div className="mt-3 flex gap-2">
            <button type="button" className={primaryButton} onClick={confirm}>
              {pending.kind === 'restore'
                ? t.snapshotRestoreAction
                : pending.kind === 'fork'
                  ? t.snapshotForkAction
                  : t.snapshotDelete}
            </button>
            <button type="button" className={plainButton} onClick={() => setPending(null)}>
              {t.cancel}
            </button>
          </div>
        </section>
      ) : null}

      <form
        className="border-t border-[var(--db-border-subtle)] pt-4"
        onSubmit={(event) => {
          event.preventDefault()
          setSaved(false)
          save.mutate({ daily, retention }, { onSuccess: () => setSaved(true) })
        }}
      >
        <h3 className="mb-2 text-sm font-semibold">{t.snapshotAutoTitle}</h3>
        <div className="flex flex-wrap items-end gap-4 text-sm">
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={daily}
              onChange={(event) => setDaily(event.target.checked)}
            />
            {t.snapshotDaily}
          </label>
          <label className="flex flex-col gap-1">
            {t.snapshotRetention}
            <input
              type="number"
              min={1}
              max={365}
              className={`${field} w-24`}
              value={retention}
              onChange={(event) => setRetention(Number(event.target.value))}
            />
          </label>
          <button type="submit" className={primaryButton} disabled={save.isPending}>
            {t.save}
          </button>
          {saved ? (
            <output className="text-[var(--db-text-muted)]">{t.snapshotSettingsSaved}</output>
          ) : null}
        </div>
      </form>
    </Modal>
  )
}
