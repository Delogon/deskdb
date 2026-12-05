// M5-S07: further backup targets and the wizard that adds them. Every backup
// is also written to each enabled target, so that a lost server does not lose
// its backups.
import { useId, useState } from 'react'
import {
  type BackupOverview,
  type BackupTarget,
  type TargetKind,
  type TargetTestResult,
  useDeleteBackupTarget,
  useSaveBackupTarget,
  useTestBackupTarget,
} from '../../../lib/api/adminBackups'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import { buttonClass, ErrorNote, inputClass, primaryButtonClass } from '../shared'

const kindLabels: Record<string, keyof Messages> = {
  s3: 'offsiteKindS3',
  sftp: 'offsiteKindSftp',
  webdav: 'offsiteKindWebdav',
  local: 'offsiteKindLocal',
}

const kindHints: Record<string, keyof Messages> = {
  s3: 'offsiteHintS3',
  sftp: 'offsiteHintSftp',
  webdav: 'offsiteHintWebdav',
  local: 'offsiteHintLocal',
}

const fieldLabels: Record<string, keyof Messages> = {
  bucket: 'offsiteFieldBucket',
  endpoint: 'offsiteFieldEndpoint',
  region: 'offsiteFieldRegion',
  prefix: 'offsiteFieldPrefix',
  accessKeyId: 'offsiteFieldAccessKeyId',
  secretAccessKey: 'offsiteFieldSecretAccessKey',
  host: 'offsiteFieldHost',
  port: 'offsiteFieldPort',
  user: 'offsiteFieldUser',
  dir: 'offsiteFieldDir',
  hostKey: 'offsiteFieldHostKey',
  password: 'offsiteFieldPassword',
  privateKey: 'offsiteFieldPrivateKey',
  keyPassphrase: 'offsiteFieldKeyPassphrase',
  url: 'offsiteFieldUrl',
}

const stepLabels: Record<string, keyof Messages> = {
  settings: 'offsiteStepSettings',
  connect: 'offsiteStepConnect',
  write: 'offsiteStepWrite',
  read: 'offsiteStepRead',
  delete: 'offsiteStepDelete',
}

const protectionLabels: Record<string, keyof Messages> = {
  none: 'offsiteProtNone',
  versioning: 'offsiteProtVersioning',
  object_lock: 'offsiteProtLock',
  versioning_object_lock: 'offsiteProtBoth',
}

/** The wording of what a bucket does to deleted or overwritten archives. */
export function ProtectionNote({ protection }: { protection?: string }) {
  const { t } = useI18n()
  const key = protection ? protectionLabels[protection] : undefined
  if (!key) return null
  return (
    <span
      className={`text-xs ${protection === 'none' ? 'text-[var(--db-danger)]' : 'text-[var(--db-text-muted)]'}`}
    >
      {t[key]}
    </span>
  )
}

function TestResult({
  result,
  onPin,
}: {
  result: TargetTestResult
  onPin: (fingerprint: string) => void
}) {
  const { t } = useI18n()
  if (result.ok) {
    return (
      <div role="status" className="space-y-1 text-sm">
        <p>{t.offsiteTestOk}</p>
        <ProtectionNote protection={result.protection} />
      </div>
    )
  }
  const step = result.step ? stepLabels[result.step] : undefined
  return (
    <div role="alert" className="space-y-2 text-sm text-[var(--db-danger)]">
      <p className="break-words">
        {fill(t.offsiteTestFailed, { step: step ? t[step] : '', error: result.error ?? '' })}
      </p>
      {result.hostKey ? (
        <div className="space-y-1 text-[var(--db-text)]">
          <p className="break-all font-mono text-xs">
            {fill(t.offsiteHostKeyPresented, {
              fingerprint: result.hostKey.fingerprint,
              type: result.hostKey.keyType,
            })}
          </p>
          <button
            type="button"
            className={buttonClass}
            onClick={() => onPin(result.hostKey?.fingerprint ?? '')}
          >
            {t.offsiteUseKey}
          </button>
        </div>
      ) : null}
    </div>
  )
}

/** The wizard: pick a type, fill in few fields, test, save. */
function TargetWizard({
  kinds,
  existing,
  canStoreSecrets,
  onDone,
}: {
  kinds: TargetKind[]
  existing?: BackupTarget
  canStoreSecrets: boolean
  onDone: () => void
}) {
  const { t } = useI18n()
  const base = useId()
  const [kind, setKind] = useState(existing?.kind ?? kinds.find((k) => k.remote)?.kind ?? 's3')
  const [name, setName] = useState(existing?.name ?? '')
  const [enabled, setEnabled] = useState(existing?.enabled ?? true)
  const [values, setValues] = useState<Record<string, string>>(existing?.values ?? {})
  const [removed, setRemoved] = useState<Record<string, boolean>>({})
  const [result, setResult] = useState<TargetTestResult | null>(null)
  const test = useTestBackupTarget()
  const save = useSaveBackupTarget()
  const info = kinds.find((k) => k.kind === kind)
  const secretSet = new Set(existing?.secretsSet ?? [])

  // Secrets left empty are left out, so that the stored ones are kept.
  const body = () => {
    const sent: Record<string, string> = {}
    for (const f of info?.fields ?? []) {
      const v = values[f.name] ?? ''
      if (f.secret) {
        if (removed[f.name]) sent[f.name] = ''
        else if (v !== '') sent[f.name] = v
      } else {
        sent[f.name] = v
      }
    }
    return {
      name: name || t.offsiteDefaultName,
      kind: kind as TargetKind['kind'],
      enabled,
      values: sent,
    }
  }

  const change = (field: string, v: string) => {
    setValues({ ...values, [field]: v })
    setResult(null)
  }

  const runTest = () =>
    test.mutate({ id: existing?.id, target: body() }, { onSuccess: (r) => setResult(r) })
  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    save.mutate({ id: existing?.id, body: body() }, { onSuccess: onDone })
  }

  return (
    <form
      onSubmit={submit}
      aria-label={existing ? t.offsiteEdit : t.offsiteAdd}
      className="max-w-xl space-y-4 rounded-xl border border-[var(--db-border)] p-4"
    >
      <ErrorNote error={save.error ?? test.error} />
      {existing ? null : (
        <fieldset className="space-y-1">
          <legend className="mb-1 text-sm font-medium">{t.offsiteKind}</legend>
          {kinds.map((k) => (
            <label key={k.kind} className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name={`${base}-kind`}
                checked={kind === k.kind}
                onChange={() => {
                  setKind(k.kind)
                  setValues({})
                  setRemoved({})
                  setResult(null)
                }}
              />
              {t[kindLabels[k.kind] ?? 'offsiteKindLocal']}
            </label>
          ))}
        </fieldset>
      )}
      <p className="text-xs text-[var(--db-text-muted)]">
        {t[kindHints[kind] ?? 'offsiteHintLocal']}
      </p>
      <div>
        <label htmlFor={`${base}-name`} className="mb-1 block text-sm font-medium">
          {t.offsiteName}
        </label>
        <input
          id={`${base}-name`}
          className={`${inputClass} w-full`}
          value={name}
          maxLength={100}
          placeholder={t.offsiteDefaultName}
          onChange={(e) => setName(e.target.value)}
        />
      </div>
      {(info?.fields ?? []).map((f) => {
        const id = `${base}-${f.name}`
        const label = t[fieldLabels[f.name] ?? 'offsiteName']
        const isSet = f.secret && secretSet.has(f.name)
        const disabled = f.secret && (!canStoreSecrets || Boolean(removed[f.name]))
        return (
          <div key={f.name}>
            <label htmlFor={id} className="mb-1 block text-sm font-medium">
              {label}
              {f.required ? <span aria-hidden="true"> *</span> : null}
            </label>
            {f.multiline ? (
              <textarea
                id={id}
                rows={4}
                className={`${inputClass} w-full font-mono text-xs`}
                autoComplete="off"
                spellCheck={false}
                value={values[f.name] ?? ''}
                disabled={disabled}
                onChange={(e) => change(f.name, e.target.value)}
              />
            ) : (
              <input
                id={id}
                type={f.secret ? 'password' : 'text'}
                autoComplete="off"
                className={`${inputClass} w-full ${f.name === 'hostKey' || f.name === 'dir' ? 'font-mono' : ''}`}
                value={values[f.name] ?? ''}
                disabled={disabled}
                onChange={(e) => change(f.name, e.target.value)}
              />
            )}
            {f.secret && !canStoreSecrets ? (
              <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.backupsNoKey}</p>
            ) : null}
            {isSet ? (
              <>
                <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.backupsSecretSet}</p>
                <label className="mt-1 flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={Boolean(removed[f.name])}
                    onChange={(e) => {
                      setRemoved({ ...removed, [f.name]: e.target.checked })
                      setResult(null)
                    }}
                  />
                  {t.backupsSecretRemove}
                </label>
              </>
            ) : null}
          </div>
        )
      })}
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        {t.offsiteEnabled}
      </label>
      <div className="flex flex-wrap items-center gap-3">
        <button type="button" className={buttonClass} disabled={test.isPending} onClick={runTest}>
          {test.isPending ? t.offsiteTesting : t.offsiteTest}
        </button>
        <button type="submit" className={primaryButtonClass} disabled={save.isPending}>
          {t.offsiteSave}
        </button>
        <button type="button" className={buttonClass} onClick={onDone}>
          {t.offsiteCancel}
        </button>
      </div>
      {result ? <TestResult result={result} onPin={(fp) => change('hostKey', fp)} /> : null}
    </form>
  )
}

function TargetRow({
  target,
  locale,
  onEdit,
}: {
  target: BackupTarget
  locale: string
  onEdit: () => void
}) {
  const { t } = useI18n()
  const remove = useDeleteBackupTarget()
  const [confirming, setConfirming] = useState(false)
  return (
    <li className="space-y-1 rounded-lg border border-[var(--db-border)] p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{target.name}</span>
        <span className="text-xs text-[var(--db-text-muted)]">
          {t[kindLabels[target.kind] ?? 'offsiteKindLocal']}
          {target.enabled ? '' : ` · ${t.offsiteDisabled}`}
        </span>
        <span className="ml-auto space-x-2">
          <button
            type="button"
            className={buttonClass}
            aria-label={fill(t.offsiteEditLabel, { name: target.name })}
            onClick={onEdit}
          >
            {t.offsiteEdit}
          </button>
          {confirming ? (
            <button
              type="button"
              className={buttonClass}
              disabled={remove.isPending}
              aria-label={fill(t.offsiteConfirmRemoveLabel, { name: target.name })}
              onClick={() => remove.mutate(target.id)}
            >
              {t.offsiteConfirmRemove}
            </button>
          ) : (
            <button
              type="button"
              className={buttonClass}
              aria-label={fill(t.offsiteRemoveLabel, { name: target.name })}
              onClick={() => setConfirming(true)}
            >
              {t.offsiteRemove}
            </button>
          )}
        </span>
      </div>
      <div className="break-all font-mono text-xs text-[var(--db-text-muted)]">
        {target.location}
      </div>
      {target.problem ? <p className="text-xs text-[var(--db-danger)]">{target.problem}</p> : null}
      <p className="text-xs">
        {target.lastStatus === 'failed' ? (
          <span className="text-[var(--db-danger)]">
            {fill(t.offsiteLastFailed, { error: target.lastError ?? '' })}
          </span>
        ) : target.lastSuccessAt ? (
          fill(t.offsiteLastOk, { when: new Date(target.lastSuccessAt).toLocaleString(locale) })
        ) : (
          <span className="text-[var(--db-text-muted)]">{t.offsiteNever}</span>
        )}{' '}
        <ProtectionNote protection={target.protection} />
      </p>
      <ErrorNote error={remove.error} />
    </li>
  )
}

/** The list of further targets and the wizard to add one. */
export function BackupTargets({ overview }: { overview: BackupOverview }) {
  const { t, locale } = useI18n()
  const [editing, setEditing] = useState<BackupTarget | 'new' | null>(null)
  const done = () => setEditing(null)
  return (
    <section className="space-y-3" aria-labelledby="offsite-title">
      <h3 id="offsite-title" className="text-sm font-semibold">
        {t.offsiteTitle}
      </h3>
      <p className="max-w-2xl text-sm text-[var(--db-text-muted)]">{t.offsiteHint}</p>
      {overview.targets.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.offsiteNone}</p>
      ) : (
        <ul className="max-w-xl space-y-2">
          {overview.targets.map((target) =>
            editing && editing !== 'new' && editing.id === target.id ? (
              <li key={target.id}>
                <TargetWizard
                  kinds={overview.targetKinds}
                  existing={target}
                  canStoreSecrets={overview.canStoreSecrets}
                  onDone={done}
                />
              </li>
            ) : (
              <TargetRow
                key={target.id}
                target={target}
                locale={locale}
                onEdit={() => setEditing(target)}
              />
            ),
          )}
        </ul>
      )}
      {editing === 'new' ? (
        <TargetWizard
          kinds={overview.targetKinds}
          canStoreSecrets={overview.canStoreSecrets}
          onDone={done}
        />
      ) : (
        <button type="button" className={primaryButtonClass} onClick={() => setEditing('new')}>
          {t.offsiteAdd}
        </button>
      )}
    </section>
  )
}
