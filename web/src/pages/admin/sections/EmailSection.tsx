import { Mail } from 'lucide-react'
import { useId, useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type EmailSettings,
  useAdminEmail,
  useSendTestEmail,
  useUpdateAdminEmail,
} from '../../../lib/api/adminOps'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, inputClass, primaryButtonClass } from '../shared'

type Tls = 'starttls' | 'tls' | 'none'

function EmailForm({ settings }: { settings: EmailSettings }) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminEmail()
  const test = useSendTestEmail()
  const ids = [useId(), useId(), useId(), useId(), useId(), useId(), useId()]
  const [host, setHost] = useState(settings.host)
  const [port, setPort] = useState(settings.port ? String(settings.port) : '')
  const [tls, setTls] = useState<Tls>(settings.tls as Tls)
  const [user, setUser] = useState(settings.user)
  const [password, setPassword] = useState('')
  const [removePassword, setRemovePassword] = useState(false)
  const [from, setFrom] = useState(settings.from)
  const [to, setTo] = useState('')
  const locked = settings.locked

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const body: Parameters<typeof update.mutate>[0] = {
      host,
      port: Number(port) || 0,
      tls,
      user,
      from,
    }
    if (removePassword) body.password = ''
    else if (password !== '') body.password = password
    update.mutate(body, {
      onSuccess: () => {
        setPassword('')
        setRemovePassword(false)
        notify(t.adminSaved)
      },
    })
  }

  const sendTest = (e: React.FormEvent) => {
    e.preventDefault()
    test.mutate({ to, lang: locale })
  }

  return (
    <div className="max-w-xl space-y-8">
      {locked ? (
        <p role="status" className="rounded-lg border border-[var(--db-border)] px-3 py-2 text-sm">
          {fill(t.opsEmailLocked, { env: settings.env ?? 'DESKDB_SMTP_HOST' })}
        </p>
      ) : null}
      <form onSubmit={submit} className="space-y-3">
        <p className="text-xs text-[var(--db-text-muted)]">{t.opsEmailHint}</p>
        <ErrorNote error={update.error} />
        <fieldset disabled={locked} className="space-y-3">
          <div>
            <label htmlFor={ids[0]} className="mb-1 block text-sm font-medium">
              {t.opsEmailHost}
            </label>
            <input
              id={ids[0]}
              className={`${inputClass} w-full`}
              value={host}
              onChange={(e) => setHost(e.target.value)}
            />
          </div>
          <div className="flex flex-wrap gap-4">
            <div>
              <label htmlFor={ids[1]} className="mb-1 block text-sm font-medium">
                {t.opsEmailPort}
              </label>
              <input
                id={ids[1]}
                type="number"
                min={0}
                max={65535}
                className={`${inputClass} w-32`}
                value={port}
                onChange={(e) => setPort(e.target.value)}
              />
            </div>
            <div>
              <label htmlFor={ids[2]} className="mb-1 block text-sm font-medium">
                {t.opsEmailTls}
              </label>
              <select
                id={ids[2]}
                className={inputClass}
                value={tls}
                onChange={(e) => setTls(e.target.value as Tls)}
              >
                <option value="starttls">{t.opsEmailTlsStart}</option>
                <option value="tls">{t.opsEmailTlsImplicit}</option>
                <option value="none">{t.opsEmailTlsNone}</option>
              </select>
            </div>
          </div>
          <div>
            <label htmlFor={ids[3]} className="mb-1 block text-sm font-medium">
              {t.opsEmailUser}
            </label>
            <input
              id={ids[3]}
              autoComplete="off"
              className={`${inputClass} w-full`}
              value={user}
              onChange={(e) => setUser(e.target.value)}
            />
          </div>
          <div>
            <label htmlFor={ids[4]} className="mb-1 block text-sm font-medium">
              {t.opsEmailPassword}
            </label>
            <input
              id={ids[4]}
              type="password"
              autoComplete="new-password"
              className={`${inputClass} w-full`}
              value={password}
              disabled={!settings.canStorePassword || removePassword}
              onChange={(e) => setPassword(e.target.value)}
            />
            <p className="mt-1 text-xs text-[var(--db-text-muted)]">
              {!settings.canStorePassword
                ? t.opsEmailNoKey
                : settings.passwordSet
                  ? t.opsEmailPasswordSet
                  : ''}
            </p>
            {settings.passwordSet && !locked ? (
              <label className="mt-1 flex items-center gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={removePassword}
                  onChange={(e) => setRemovePassword(e.target.checked)}
                />
                {t.opsEmailPasswordRemove}
              </label>
            ) : null}
          </div>
          <div>
            <label htmlFor={ids[5]} className="mb-1 block text-sm font-medium">
              {t.opsEmailFrom}
            </label>
            <input
              id={ids[5]}
              className={`${inputClass} w-full`}
              value={from}
              onChange={(e) => setFrom(e.target.value)}
            />
          </div>
        </fieldset>
        {locked ? null : (
          <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
            {t.save}
          </button>
        )}
      </form>

      <form onSubmit={sendTest} className="space-y-3">
        <h3 className="text-sm font-semibold">{t.opsEmailTest}</h3>
        <ErrorNote error={test.error} />
        <div className="flex flex-wrap items-end gap-3">
          <div className="min-w-60 flex-1">
            <label htmlFor={ids[6]} className="mb-1 block text-sm font-medium">
              {t.opsEmailTestTo}
            </label>
            <input
              id={ids[6]}
              type="email"
              required
              className={`${inputClass} w-full`}
              value={to}
              onChange={(e) => setTo(e.target.value)}
            />
          </div>
          <button type="submit" className={primaryButtonClass} disabled={test.isPending}>
            {t.opsEmailTestSend}
          </button>
        </div>
        {test.data ? (
          <p role="status" className="text-sm">
            {test.data.ok
              ? t.opsEmailTestOk
              : fill(t.opsEmailTestFailed, { error: test.data.error ?? '' })}
          </p>
        ) : null}
      </form>
    </div>
  )
}

/** The SMTP settings and a test message. */
export function EmailSection() {
  const { t } = useI18n()
  const email = useAdminEmail()
  if (email.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (email.error || !email.data) return <ErrorNote error={email.error} />
  return <EmailForm key={JSON.stringify(email.data)} settings={email.data} />
}

export const section: AdminSection = {
  id: 'email',
  label: 'opsSectionEmail',
  icon: Mail,
  order: 70,
  Component: EmailSection,
}
