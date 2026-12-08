import { HardDrive } from 'lucide-react'
import { lazy, Suspense, useId, useState } from 'react'
import { formatBytes } from '../../../components/SnapshotsModal'
import { useToast } from '../../../components/Toast'
import {
  type BackupOverview,
  type BackupRun,
  hasActiveRun,
  useAdminBackups,
  useDownloadLink,
  useRestoreCommand,
  useStartBackup,
  useUpdateBackupSettings,
} from '../../../lib/api/adminBackups'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote, inputClass, primaryButtonClass } from '../shared'
import { BackupTargets, ProtectionNote } from './BackupTargets'

// Point-in-time recovery loads on its own so the admin route stays inside the web bundle budget.
const PitrPanel = lazy(() => import('./PitrPanel').then((m) => ({ default: m.PitrPanel })))

type Encryption = 'recovery_key' | 'passphrase' | 'instance_key' | 'none'

const statusLabels: Record<string, keyof Messages> = {
  queued: 'backupsStatusQueued',
  running: 'backupsStatusRunning',
  retrying: 'backupsStatusRetrying',
  succeeded: 'backupsStatusSucceeded',
  failed: 'backupsStatusFailed',
}

function Field({
  id,
  label,
  locked,
  children,
}: {
  id: string
  label: string
  locked?: string
  children: React.ReactNode
}) {
  const { t } = useI18n()
  return (
    <div>
      <label htmlFor={id} className="mb-1 block text-sm font-medium">
        {label}
      </label>
      {children}
      {locked ? (
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">
          {fill(t.backupsLocked, { env: locked })}
        </p>
      ) : null}
    </div>
  )
}

function SettingsForm({ overview }: { overview: BackupOverview }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateBackupSettings()
  const s = overview.settings
  const locked = overview.locked
  const base = useId()
  const ids = (n: number) => `${base}-${n}`
  const [schedule, setSchedule] = useState(s.schedule)
  const [target, setTarget] = useState<'local' | 's3'>(s.target)
  const [localDir, setLocalDir] = useState(s.localDir)
  const [bucket, setBucket] = useState(s.s3Bucket)
  const [endpoint, setEndpoint] = useState(s.s3Endpoint)
  const [region, setRegion] = useState(s.s3Region)
  const [prefix, setPrefix] = useState(s.s3Prefix)
  const [accessKey, setAccessKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [keepLast, setKeepLast] = useState(String(s.keepLast))
  const [keepDaily, setKeepDaily] = useState(String(s.keepDaily))
  const [keepWeekly, setKeepWeekly] = useState(String(s.keepWeekly))
  const [keepMonthly, setKeepMonthly] = useState(String(s.keepMonthly))
  const [encryption, setEncryption] = useState<Encryption>(s.encryption)
  const [passphrase, setPassphrase] = useState('')
  const [removed, setRemoved] = useState<Record<string, boolean>>({})

  const secretValue = (name: string, value: string): string | undefined => {
    if (removed[name]) return ''
    return value === '' ? undefined : value
  }

  const submit = (e?: React.FormEvent) => {
    e?.preventDefault()
    update.mutate(
      {
        schedule,
        target,
        localDir,
        s3Bucket: bucket,
        s3Endpoint: endpoint,
        s3Region: region,
        s3Prefix: prefix,
        keepLast: Number(keepLast) || 0,
        keepDaily: Number(keepDaily) || 0,
        keepWeekly: Number(keepWeekly) || 0,
        keepMonthly: Number(keepMonthly) || 0,
        encryption,
        s3AccessKeyId: locked.s3AccessKeyId ? undefined : secretValue('s3AccessKeyId', accessKey),
        s3SecretAccessKey: locked.s3SecretAccessKey
          ? undefined
          : secretValue('s3SecretAccessKey', secretKey),
        passphrase: locked.passphrase ? undefined : secretValue('passphrase', passphrase),
      },
      {
        onSuccess: () => {
          setAccessKey('')
          setSecretKey('')
          setPassphrase('')
          setRemoved({})
          notify(t.adminSaved)
        },
      },
    )
  }

  const secretInput = (
    name: 's3AccessKeyId' | 's3SecretAccessKey' | 'passphrase',
    id: string,
    label: string,
    isSet: boolean,
    value: string,
    onChange: (v: string) => void,
    type: 'text' | 'password',
  ) => (
    <Field id={id} label={label} locked={locked[name]}>
      <input
        id={id}
        type={type}
        autoComplete="off"
        className={`${inputClass} w-full`}
        value={value}
        disabled={!overview.canStoreSecrets || removed[name] || Boolean(locked[name])}
        onChange={(e) => onChange(e.target.value)}
      />
      <p className="mt-1 text-xs text-[var(--db-text-muted)]">
        {!overview.canStoreSecrets ? t.backupsNoKey : isSet ? t.backupsSecretSet : ''}
      </p>
      {isSet && !locked[name] ? (
        <label className="mt-1 flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            checked={Boolean(removed[name])}
            onChange={(e) => setRemoved({ ...removed, [name]: e.target.checked })}
          />
          {t.backupsSecretRemove}
        </label>
      ) : null}
    </Field>
  )

  return (
    <form onSubmit={submit} className="max-w-xl space-y-5">
      <ErrorNote error={update.error} onRetry={() => submit()} />
      <Field id={ids(0)} label={t.backupsSchedule} locked={locked.schedule}>
        <input
          id={ids(0)}
          className={`${inputClass} w-full font-mono`}
          value={schedule}
          disabled={Boolean(locked.schedule)}
          placeholder="15 3 * * *"
          onChange={(e) => setSchedule(e.target.value)}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.backupsScheduleHint}</p>
      </Field>

      <Field id={ids(1)} label={t.backupsTarget} locked={locked.target}>
        <select
          id={ids(1)}
          className={inputClass}
          value={target}
          disabled={Boolean(locked.target)}
          onChange={(e) => setTarget(e.target.value as 'local' | 's3')}
        >
          <option value="local">{t.backupsTargetLocal}</option>
          <option value="s3">{t.backupsTargetS3}</option>
        </select>
      </Field>

      {target === 'local' ? (
        <Field id={ids(2)} label={t.backupsLocalDir} locked={locked.localDir}>
          <input
            id={ids(2)}
            className={`${inputClass} w-full font-mono`}
            value={localDir}
            disabled={Boolean(locked.localDir)}
            placeholder={overview.defaultDir}
            onChange={(e) => setLocalDir(e.target.value)}
          />
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">
            {fill(t.backupsLocalDirHint, { dir: overview.defaultDir })}
          </p>
        </Field>
      ) : (
        <fieldset className="space-y-3">
          <Field id={ids(3)} label={t.backupsS3Bucket} locked={locked.s3Bucket}>
            <input
              id={ids(3)}
              className={`${inputClass} w-full`}
              value={bucket}
              disabled={Boolean(locked.s3Bucket)}
              onChange={(e) => setBucket(e.target.value)}
            />
          </Field>
          <Field id={ids(4)} label={t.backupsS3Endpoint} locked={locked.s3Endpoint}>
            <input
              id={ids(4)}
              className={`${inputClass} w-full`}
              value={endpoint}
              disabled={Boolean(locked.s3Endpoint)}
              placeholder="https://s3.example.org"
              onChange={(e) => setEndpoint(e.target.value)}
            />
          </Field>
          <div className="flex flex-wrap gap-4">
            <Field id={ids(5)} label={t.backupsS3Region} locked={locked.s3Region}>
              <input
                id={ids(5)}
                className={`${inputClass} w-40`}
                value={region}
                disabled={Boolean(locked.s3Region)}
                onChange={(e) => setRegion(e.target.value)}
              />
            </Field>
            <Field id={ids(6)} label={t.backupsS3Prefix} locked={locked.s3Prefix}>
              <input
                id={ids(6)}
                className={`${inputClass} w-56`}
                value={prefix}
                disabled={Boolean(locked.s3Prefix)}
                onChange={(e) => setPrefix(e.target.value)}
              />
            </Field>
          </div>
          {secretInput(
            's3AccessKeyId',
            ids(7),
            t.backupsS3AccessKey,
            s.s3AccessKeyIdSet,
            accessKey,
            setAccessKey,
            'text',
          )}
          {secretInput(
            's3SecretAccessKey',
            ids(8),
            t.backupsS3SecretKey,
            s.s3SecretAccessKeySet,
            secretKey,
            setSecretKey,
            'password',
          )}
        </fieldset>
      )}

      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t.backupsRetention}</legend>
        <p className="text-xs text-[var(--db-text-muted)]">{t.backupsRetentionHint}</p>
        <div className="flex flex-wrap gap-4">
          {(
            [
              ['keepLast', t.backupsKeepLast, keepLast, setKeepLast, ids(9)],
              ['keepDaily', t.backupsKeepDaily, keepDaily, setKeepDaily, ids(10)],
              ['keepWeekly', t.backupsKeepWeekly, keepWeekly, setKeepWeekly, ids(11)],
              ['keepMonthly', t.backupsKeepMonthly, keepMonthly, setKeepMonthly, ids(12)],
            ] as const
          ).map(([name, label, value, set, id]) => (
            <Field key={name} id={id} label={label} locked={locked[name]}>
              <input
                id={id}
                type="number"
                min={0}
                max={10000}
                className={`${inputClass} w-24`}
                value={value}
                disabled={Boolean(locked[name])}
                onChange={(e) => set(e.target.value)}
              />
            </Field>
          ))}
        </div>
      </fieldset>

      <Field id={ids(13)} label={t.backupsEncryption} locked={locked.encryption}>
        <select
          id={ids(13)}
          className={inputClass}
          value={encryption}
          disabled={Boolean(locked.encryption)}
          onChange={(e) => setEncryption(e.target.value as Encryption)}
        >
          <option value="recovery_key">{t.backupsEncRecovery}</option>
          <option value="none">{t.backupsEncNone}</option>
          <option value="passphrase">{t.backupsEncPassphrase}</option>
          <option value="instance_key">{t.backupsEncInstance}</option>
        </select>
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">
          {encryption === 'recovery_key'
            ? t.backupsEncRecoveryHint
            : encryption === 'none'
              ? t.backupsEncNoneWarning
              : t.backupsEncHint}
        </p>
      </Field>
      {encryption === 'passphrase'
        ? secretInput(
            'passphrase',
            ids(14),
            t.backupsPassphrase,
            s.passphraseSet,
            passphrase,
            setPassphrase,
            'password',
          )
        : null}

      <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
        {t.save}
      </button>
    </form>
  )
}

function RunRow({ run, locale }: { run: BackupRun; locale: string }) {
  const { t } = useI18n()
  const restore = useRestoreCommand()
  const link = useDownloadLink()
  const [shown, setShown] = useState(false)
  const statusKey = statusLabels[run.status]
  const status = statusKey ? t[statusKey] : run.status

  const download = () =>
    link.mutate(run.id, {
      onSuccess: (data) => {
        const a = document.createElement('a')
        a.href = data.url
        a.download = run.name
        document.body.appendChild(a)
        a.click()
        a.remove()
      },
    })
  const showCommand = () => {
    if (shown) {
      setShown(false)
      return
    }
    restore.mutate(run.id, { onSuccess: () => setShown(true) })
  }
  return (
    <>
      <tr className="border-t border-[var(--db-border-subtle)] align-top">
        <td className="whitespace-nowrap px-3 py-2">
          {new Date(run.createdAt).toLocaleString(locale)}
        </td>
        <td className="px-3 py-2">
          {run.trigger === 'scheduled' ? t.backupsTriggerScheduled : t.backupsTriggerManual}
        </td>
        <td className="px-3 py-2">
          <span className={run.status === 'failed' ? 'font-medium text-[var(--db-danger)]' : ''}>
            {status}
          </span>
          {run.attempts > 1 ? (
            <span className="ml-1 text-xs text-[var(--db-text-muted)]">
              {fill(t.backupsAttempts, { n: run.attempts })}
            </span>
          ) : null}
          {run.error ? <div className="mt-1 break-words text-xs">{run.error}</div> : null}
          {run.warning ? (
            <div className="mt-1 break-words text-xs text-[var(--db-text-muted)]">
              {run.warning}
            </div>
          ) : null}
        </td>
        <td className="px-3 py-2 tabular-nums">
          {run.sizeBytes != null ? formatBytes(run.sizeBytes, locale) : ''}
        </td>
        <td className="max-w-xs px-3 py-2">
          {run.name ? <div className="break-all font-mono text-xs">{run.location}</div> : null}
          {run.encryption !== 'none' ? (
            <span className="text-xs text-[var(--db-text-muted)]">{t.backupsEncrypted}</span>
          ) : null}
          {run.prunedAt ? (
            <span className="ml-2 text-xs text-[var(--db-text-muted)]">{t.backupsPruned}</span>
          ) : null}
          {run.missingAt ? (
            <span className="ml-2 text-xs text-[var(--db-danger)]">{t.backupsMissing}</span>
          ) : null}
          {run.protection ? (
            <div>
              <ProtectionNote protection={run.protection} />
            </div>
          ) : null}
          {run.copies.length > 0 ? (
            <ul className="mt-1 space-y-0.5 text-xs">
              {run.copies.map((c) => (
                <li
                  key={`${c.targetId ?? c.label}`}
                  className={c.status === 'failed' ? 'text-[var(--db-danger)]' : ''}
                >
                  {c.status === 'failed'
                    ? fill(t.offsiteCopyFailed, { name: c.label, error: c.error ?? '' })
                    : fill(t.offsiteCopyOk, { name: c.label })}
                  {c.prunedAt ? ` · ${t.backupsPruned}` : ''}
                </li>
              ))}
            </ul>
          ) : null}
        </td>
        <td className="space-x-2 whitespace-nowrap px-3 py-2 text-right">
          {run.downloadable ? (
            <button
              type="button"
              className={buttonClass}
              disabled={link.isPending}
              aria-label={fill(t.backupsDownloadLabel, { name: run.name })}
              onClick={download}
            >
              {t.backupsDownload}
            </button>
          ) : null}
          {run.status === 'succeeded' && !run.prunedAt && !run.missingAt ? (
            <button
              type="button"
              className={buttonClass}
              aria-expanded={shown}
              aria-label={fill(t.backupsRestoreLabel, { name: run.name })}
              onClick={showCommand}
            >
              {t.backupsRestoreCommand}
            </button>
          ) : null}
        </td>
      </tr>
      {shown && restore.data ? (
        <tr className="border-t border-[var(--db-border-subtle)]">
          <td colSpan={6} className="px-3 py-3">
            <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.backupsRestoreHint}</p>
            <pre className="overflow-x-auto rounded-lg bg-[var(--db-surface)] p-3 text-xs">
              {restore.data.command}
            </pre>
            {restore.data.encryption === 'recovery_key' ? (
              <p className="mt-2 text-xs text-[var(--db-text-muted)]">{t.backupsRestoreKit}</p>
            ) : null}
            {restore.data.encryption === 'instance_key' ? (
              <p className="mt-2 text-xs text-[var(--db-text-muted)]">{t.backupsRestoreInstance}</p>
            ) : null}
            <button
              type="button"
              className={`${buttonClass} mt-2`}
              onClick={() => void navigator.clipboard?.writeText(restore.data?.command ?? '')}
            >
              {t.backupsCopy}
            </button>
          </td>
        </tr>
      ) : null}
      {link.error || restore.error ? (
        <tr>
          <td colSpan={6} className="px-3 py-2">
            <ErrorNote error={link.error ?? restore.error} />
          </td>
        </tr>
      ) : null}
    </>
  )
}

/** Backup settings, "Back up now" and the history of runs. */
export function BackupsSection() {
  const { t, locale } = useI18n()
  const backups = useAdminBackups()
  const start = useStartBackup()
  if (backups.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (backups.error || !backups.data) return <ErrorNote error={backups.error} />
  const overview = backups.data
  const busy = hasActiveRun(overview)

  return (
    <div className="space-y-8">
      <section className="space-y-3">
        <p className="max-w-2xl text-sm text-[var(--db-text-muted)]">{t.backupsHint}</p>
        <div className="flex flex-wrap items-center gap-3">
          <button
            type="button"
            className={primaryButtonClass}
            disabled={busy || start.isPending}
            onClick={() => start.mutate()}
          >
            {busy ? t.backupsRunning : t.backupsRunNow}
          </button>
          <span className="text-sm text-[var(--db-text-muted)]">
            {overview.nextRunAt
              ? fill(t.backupsNext, { when: new Date(overview.nextRunAt).toLocaleString(locale) })
              : t.backupsNoSchedule}
          </span>
        </div>
        <ErrorNote error={start.error} />
        {overview.defaultSchedule?.upgraded ? (
          <p
            role="status"
            className="max-w-2xl rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3 text-sm"
          >
            {fill(t.backupsDefaultNotice, {
              time: overview.defaultSchedule.localTime,
              zone: overview.defaultSchedule.timeZone,
            })}
          </p>
        ) : null}
      </section>

      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t.backupsSettings}</h3>
        <SettingsForm
          key={JSON.stringify([overview.settings, overview.locked])}
          overview={overview}
        />
      </section>

      <BackupTargets overview={overview} />

      <Suspense fallback={null}>
        <PitrPanel />
      </Suspense>

      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t.backupsHistory}</h3>
        {overview.runs.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.backupsNone}</p>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
            <table className="w-full text-left text-sm">
              <caption className="sr-only">{t.backupsHistory}</caption>
              <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
                <tr>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.backupsColWhen}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.backupsColTrigger}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.backupsColStatus}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.backupsColSize}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    {t.backupsColArchive}
                  </th>
                  <th scope="col" className="px-3 py-2 font-medium">
                    <span className="sr-only">{t.adminUserActions}</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {overview.runs.map((run) => (
                  <RunRow key={run.id} run={run} locale={locale} />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'backups',
  label: 'backupsSection',
  icon: HardDrive,
  order: 50,
  Component: BackupsSection,
}
