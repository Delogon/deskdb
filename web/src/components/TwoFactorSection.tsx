import { Copy, Fingerprint, Pencil, Smartphone, Trash2 } from 'lucide-react'
import { type FormEvent, useEffect, useId, useMemo, useState } from 'react'
import { describe as describeError, needsReauthentication } from '../lib/api/errors'
import {
  type TotpEnrolment,
  useAddPasskey,
  useConfirmTotp,
  useDeletePasskey,
  useDisableTotp,
  useRenamePasskey,
  useReplaceRecoveryCodes,
  useStartTotp,
  useTwoFactor,
} from '../lib/api/twoFactor'
import { fill, useI18n } from '../lib/i18n'
import { passkeyCancelled, passkeysSupported } from '../lib/webauthn'
import { ReauthPrompt } from './ReauthPrompt'
import { useToast } from './Toast'

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-xs font-medium text-[var(--db-accent-text)] transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const quietClass =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const iconClass =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const dangerIconClass =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]'

/**
 * The second factors of the signed-in person: the authenticator app,
 * recovery codes and passkeys. Changes to them need a recent sign-in; when
 * the server asks for one, the person confirms who they are and the change
 * runs again.
 */
export function TwoFactorSection({
  open,
  onReady,
}: {
  open: boolean
  /**
   * Called with true once the account has a second factor and its recovery
   * codes were saved (the person pressed "I saved them"), and with false
   * otherwise. The first-run setup and the enrolment page wait for it.
   */
  onReady?: (ready: boolean) => void
}) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const status = useTwoFactor(open)
  const startTotp = useStartTotp()
  const confirmTotp = useConfirmTotp()
  const disableTotp = useDisableTotp()
  const replaceCodes = useReplaceRecoveryCodes()
  const addPasskey = useAddPasskey()
  const renamePasskey = useRenamePasskey()
  const deletePasskey = useDeletePasskey()

  const [enrolment, setEnrolment] = useState<TotpEnrolment | null>(null)
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const [passkeyName, setPasskeyName] = useState('')
  const [editing, setEditing] = useState<{ id: string; name: string } | null>(null)
  const [retry, setRetry] = useState<(() => void) | null>(null)
  const [problem, setProblem] = useState<unknown>(null)
  const ids = useId()
  const date = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }), [locale])

  /** Runs a change; when it needs a recent sign-in, asks for one and runs it again after. */
  const guarded = (action: (onError: (error: unknown) => void) => void) => {
    setProblem(null)
    const run = () =>
      action((error) => {
        if (needsReauthentication(error)) setRetry(() => run)
        else if (!passkeyCancelled(error)) setProblem(error)
      })
    run()
  }

  const showCodes = (list: string[] | null | undefined) => {
    if (list && list.length > 0) setCodes(list)
  }

  const beginTotp = () =>
    guarded((onError) => startTotp.mutate(undefined, { onSuccess: setEnrolment, onError }))

  const submitTotp = (e: FormEvent) => {
    e.preventDefault()
    const value = code.trim()
    if (!value) return
    guarded((onError) =>
      confirmTotp.mutate(value, {
        onSuccess: (result) => {
          setEnrolment(null)
          setCode('')
          showCodes(result.codes)
          notify(t.totpEnabled, 'success')
        },
        onError,
      }),
    )
  }

  const submitPasskey = (e: FormEvent) => {
    e.preventDefault()
    const name = passkeyName.trim()
    if (!name) return
    guarded((onError) =>
      addPasskey.mutate(name, {
        onSuccess: (result) => {
          setPasskeyName('')
          showCodes(result.recoveryCodes)
          notify(t.passkeyAdded, 'success')
        },
        onError,
      }),
    )
  }

  const submitRename = (e: FormEvent) => {
    e.preventDefault()
    if (!editing) return
    const target = editing
    if (!target.name.trim()) return
    guarded((onError) =>
      renamePasskey.mutate(
        { id: target.id, name: target.name.trim() },
        { onSuccess: () => setEditing(null), onError },
      ),
    )
  }

  const data = status.data
  const ready = Boolean(data?.enabled) && codes === null
  useEffect(() => {
    onReady?.(ready)
  }, [ready, onReady])
  const passkeys = data?.passkeys ?? []
  const supported = passkeysSupported()

  return (
    <section aria-labelledby={`${ids}-title`} className="mt-6">
      <h3 id={`${ids}-title`} className="text-sm font-semibold">
        {t.twoFactorTitle}
        {data ? (
          <span
            className={`ml-2 rounded-full px-2 py-0.5 text-[11px] font-medium ${
              data.enabled
                ? 'bg-[var(--db-accent)]/15 text-[var(--db-accent)]'
                : 'bg-[var(--db-surface-hover)] text-[var(--db-text-muted)]'
            }`}
          >
            {data.enabled ? t.twoFactorOn : t.twoFactorOff}
          </span>
        ) : null}
      </h3>
      <p className="mb-3 text-xs text-[var(--db-text-muted)]">{t.twoFactorHint}</p>

      {(problem ?? status.error) ? (
        <div
          role="alert"
          className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {describeError(problem ?? status.error)}
        </div>
      ) : null}

      {retry ? (
        <div className="mb-3">
          <ReauthPrompt
            onDone={() => {
              const again = retry
              setRetry(null)
              again()
            }}
            onCancel={() => setRetry(null)}
          />
        </div>
      ) : null}

      {codes ? (
        <div
          role="status"
          className="mb-3 rounded-lg border border-[var(--db-accent)]/40 bg-[var(--db-surface-subtle)] p-3"
        >
          <p className="text-sm font-semibold">{t.recoveryNew}</p>
          <p className="mt-1 mb-2 text-xs text-[var(--db-text-muted)]">{t.recoverySave}</p>
          <ul className="grid grid-cols-2 gap-1 font-mono text-sm" aria-label={t.recoveryTitle}>
            {codes.map((c) => (
              <li key={c}>{c}</li>
            ))}
          </ul>
          <div className="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              onClick={() => {
                void navigator.clipboard
                  ?.writeText(codes.join('\n'))
                  .then(() => notify(t.recoveryCopied, 'info'))
              }}
              className={quietClass}
            >
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              {t.recoveryCopy}
            </button>
            <button type="button" onClick={() => setCodes(null)} className={buttonClass}>
              {t.recoveryDone}
            </button>
          </div>
        </div>
      ) : null}

      {data ? (
        <div className="divide-y divide-[var(--db-border-subtle)] rounded-lg border border-[var(--db-border-subtle)]">
          <div className="px-3 py-2.5">
            <div className="flex items-center justify-between gap-3">
              <span className="inline-flex items-center gap-2 text-sm font-medium">
                <Smartphone aria-hidden="true" className="h-4 w-4 text-[var(--db-text-muted)]" />
                {t.totpTitle}
              </span>
              {data.totp ? (
                <button
                  type="button"
                  disabled={disableTotp.isPending}
                  onClick={() =>
                    guarded((onError) =>
                      disableTotp.mutate(undefined, {
                        onSuccess: () => notify(t.totpRemoved, 'info'),
                        onError,
                      }),
                    )
                  }
                  className={quietClass}
                >
                  {t.totpRemove}
                </button>
              ) : data.totpAvailable && !enrolment ? (
                <button
                  type="button"
                  disabled={startTotp.isPending}
                  onClick={beginTotp}
                  className={quietClass}
                >
                  {t.totpSetUp}
                </button>
              ) : null}
            </div>
            {!data.totp && !data.totpAvailable ? (
              <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.totpUnavailable}</p>
            ) : null}
            {enrolment ? (
              <div className="mt-3 space-y-3">
                <p className="text-xs text-[var(--db-text-muted)]">{t.totpScan}</p>
                <img
                  src={enrolment.qrCode}
                  alt={t.totpQrAlt}
                  width={176}
                  height={176}
                  className="rounded-md bg-white p-2"
                />
                <p className="text-xs">
                  {t.totpKey}:{' '}
                  <code className="font-mono text-sm break-all select-all">{enrolment.secret}</code>
                </p>
                <form onSubmit={submitTotp} className="flex flex-wrap items-end gap-2">
                  <div className="min-w-40 flex-1">
                    <label htmlFor={`${ids}-totp`} className="mb-1 block text-xs font-medium">
                      {t.totpCode}
                    </label>
                    <input
                      id={`${ids}-totp`}
                      type="text"
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      value={code}
                      onChange={(e) => setCode(e.target.value)}
                      className={inputClass}
                    />
                  </div>
                  <button
                    type="submit"
                    disabled={confirmTotp.isPending || !code.trim()}
                    className={buttonClass}
                  >
                    {t.totpConfirm}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setEnrolment(null)
                      setCode('')
                    }}
                    className={quietClass}
                  >
                    {t.cancel}
                  </button>
                </form>
              </div>
            ) : null}
          </div>

          {data.enabled ? (
            <div className="flex items-center justify-between gap-3 px-3 py-2.5">
              <div>
                <p className="text-sm font-medium">{t.recoveryTitle}</p>
                <p className="text-xs text-[var(--db-text-muted)]">
                  {fill(t.recoveryLeft, { count: data.recoveryCodesLeft })}
                </p>
              </div>
              <button
                type="button"
                disabled={replaceCodes.isPending}
                onClick={() =>
                  guarded((onError) =>
                    replaceCodes.mutate(undefined, {
                      onSuccess: (result) => showCodes(result.codes),
                      onError,
                    }),
                  )
                }
                className={quietClass}
              >
                {t.recoveryReplace}
              </button>
            </div>
          ) : null}

          <div className="px-3 py-2.5">
            <p className="inline-flex items-center gap-2 text-sm font-medium">
              <Fingerprint aria-hidden="true" className="h-4 w-4 text-[var(--db-text-muted)]" />
              {t.passkeysTitle}
            </p>
            <p className="text-xs text-[var(--db-text-muted)]">{t.passkeysHint}</p>
            {passkeys.length === 0 ? (
              <p className="mt-2 text-xs text-[var(--db-text-muted)]">{t.passkeyNone}</p>
            ) : (
              <ul className="mt-2 space-y-1">
                {passkeys.map((passkey) => (
                  <li key={passkey.id} className="flex items-center justify-between gap-2">
                    {editing?.id === passkey.id ? (
                      <form onSubmit={submitRename} className="flex flex-1 items-center gap-2">
                        <input
                          aria-label={fill(t.passkeyRename, { name: passkey.name })}
                          value={editing.name}
                          maxLength={100}
                          onChange={(e) => setEditing({ id: passkey.id, name: e.target.value })}
                          className={inputClass}
                        />
                        <button
                          type="submit"
                          disabled={renamePasskey.isPending}
                          className={buttonClass}
                        >
                          {t.save}
                        </button>
                        <button
                          type="button"
                          onClick={() => setEditing(null)}
                          className={quietClass}
                        >
                          {t.cancel}
                        </button>
                      </form>
                    ) : (
                      <>
                        <div className="min-w-0">
                          <p className="truncate text-sm">{passkey.name}</p>
                          <p className="text-xs text-[var(--db-text-muted)]">
                            {passkey.lastUsedAt
                              ? fill(t.passkeyLastUsed, {
                                  date: date.format(new Date(passkey.lastUsedAt)),
                                })
                              : t.passkeyNeverUsed}
                          </p>
                        </div>
                        <div className="flex shrink-0 gap-1">
                          <button
                            type="button"
                            onClick={() => setEditing({ id: passkey.id, name: passkey.name })}
                            aria-label={fill(t.passkeyRename, { name: passkey.name })}
                            title={fill(t.passkeyRename, { name: passkey.name })}
                            className={iconClass}
                          >
                            <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={deletePasskey.isPending}
                            onClick={() =>
                              guarded((onError) =>
                                deletePasskey.mutate(passkey.id, {
                                  onSuccess: () => notify(t.passkeyRemoved, 'info'),
                                  onError,
                                }),
                              )
                            }
                            aria-label={fill(t.passkeyRemove, { name: passkey.name })}
                            title={fill(t.passkeyRemove, { name: passkey.name })}
                            className={dangerIconClass}
                          >
                            <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {supported ? (
              <form onSubmit={submitPasskey} className="mt-3 flex flex-wrap items-end gap-2">
                <div className="min-w-40 flex-1">
                  <label htmlFor={`${ids}-passkey`} className="mb-1 block text-xs font-medium">
                    {t.passkeyName}
                  </label>
                  <input
                    id={`${ids}-passkey`}
                    value={passkeyName}
                    maxLength={100}
                    placeholder={t.passkeyNamePlaceholder}
                    onChange={(e) => setPasskeyName(e.target.value)}
                    className={inputClass}
                  />
                </div>
                <button
                  type="submit"
                  disabled={addPasskey.isPending || !passkeyName.trim()}
                  className={buttonClass}
                >
                  {t.passkeyAdd}
                </button>
              </form>
            ) : (
              <p className="mt-2 text-xs text-[var(--db-text-muted)]">{t.passkeysUnsupported}</p>
            )}
          </div>
        </div>
      ) : null}
    </section>
  )
}
