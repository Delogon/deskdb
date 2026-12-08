import { Link } from '@tanstack/react-router'
import { BellRing } from 'lucide-react'
import { Fragment, type ReactNode, useId, useState } from 'react'
import { adminSectionOf } from '../../../components/AlertBanner'
import { useToast } from '../../../components/Toast'
import {
  type AlertView,
  type ChannelSettings,
  useAcknowledgeAlert,
  useAdminAlerts,
  useAlertChannels,
  useTestAlertChannels,
  useUpdateAlertChannels,
} from '../../../lib/api/adminAlerts'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote, inputClass, primaryButtonClass } from '../shared'

const severityLabels: Record<AlertView['severity'], keyof Messages> = {
  info: 'alertsSeverityInfo',
  warning: 'alertsSeverityWarning',
  critical: 'alertsSeverityCritical',
}

/** `code` spans of a line as <code> elements; everything else stays text. */
function inlineCode(text: string): ReactNode[] {
  return text.split(/(`[^`]+`)/).map((part, index) =>
    part.length > 2 && part.startsWith('`') && part.endsWith('`') ? (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts never reorder
      <code key={index} className="font-mono text-xs">
        {part.slice(1, -1)}
      </code>
    ) : (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts never reorder
      <Fragment key={index}>{part.replaceAll('**', '')}</Fragment>
    ),
  )
}

/**
 * An alert's text: lines that start with "* " or "- " form a list, `code`
 * becomes <code>, other lines stay paragraphs. It builds React elements only,
 * so nothing in the text can inject markup.
 */
export function AlertText({ text }: { text: string }) {
  const blocks: ({ list: false; line: string } | { list: true; items: string[] })[] = []
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const item = /^[*-]\s+(.*)$/.exec(line)
    const last = blocks.at(-1)
    if (item) {
      if (last?.list) last.items.push(item[1] ?? '')
      else blocks.push({ list: true, items: [item[1] ?? ''] })
    } else blocks.push({ list: false, line })
  }
  return (
    <div className="space-y-1 text-sm text-[var(--db-text-muted)]">
      {blocks.map((block, index) =>
        block.list ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: the blocks never reorder
          <ul key={index} className="list-disc space-y-0.5 pl-5">
            {block.items.map((item, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: the items never reorder
              <li key={i}>{inlineCode(item)}</li>
            ))}
          </ul>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: the blocks never reorder
          <p key={index}>{inlineCode(block.line)}</p>
        ),
      )}
    </div>
  )
}

function AlertRow({ alert, history }: { alert: AlertView; history?: boolean }) {
  const { t, locale } = useI18n()
  const acknowledge = useAcknowledgeAlert()
  const section = adminSectionOf(alert.path)
  const when = (iso: string) => new Date(iso).toLocaleString(locale)
  return (
    <li className="space-y-1 rounded-lg border border-[var(--db-border)] px-3.5 py-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-medium">{alert.title}</span>
        <span className="rounded-full border border-[var(--db-border)] px-2 py-0.5 text-xs">
          {t[severityLabels[alert.severity]]}
        </span>
        <code className="font-mono text-xs text-[var(--db-text-muted)]">{alert.key}</code>
      </div>
      <AlertText text={alert.message} />
      <p className="text-xs text-[var(--db-text-muted)]">
        {fill(t.alertsSince, { time: when(alert.firstSeenAt) })}
        {alert.clearedAt ? ` · ${fill(t.alertsClearedAt, { time: when(alert.clearedAt) })}` : null}
        {alert.acknowledgedAt
          ? ` · ${fill(t.alertsAcknowledgedAt, { time: when(alert.acknowledgedAt) })}`
          : null}
      </p>
      {history ? null : (
        <div className="flex flex-wrap items-center gap-3 pt-1 text-sm">
          {section ? (
            <Link
              to="/admin/$section"
              params={{ section }}
              className="text-[var(--db-accent)] underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.alertsFix}
            </Link>
          ) : null}
          {alert.acknowledgedAt ? null : (
            <button
              type="button"
              className={buttonClass}
              disabled={acknowledge.isPending}
              onClick={() => acknowledge.mutate(alert.id)}
            >
              {t.alertsAcknowledge}
            </button>
          )}
        </div>
      )}
    </li>
  )
}

const channelLabels: Record<string, keyof Messages> = {
  webhook: 'alertsChannelWebhook',
  ntfy: 'alertsChannelNtfy',
  heartbeat: 'alertsChannelHeartbeat',
}

function ChannelsForm({ settings }: { settings: ChannelSettings }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAlertChannels()
  const test = useTestAlertChannels()
  const ids = [useId(), useId(), useId(), useId(), useId()]
  const [email, setEmail] = useState(settings.emailEnabled)
  const [webhook, setWebhook] = useState(settings.webhookUrl)
  const [language, setLanguage] = useState<'en' | 'de'>(settings.language)
  // A stored URL is never sent back: typing replaces it, the box removes it.
  const [ntfy, setNtfy] = useState('')
  const [removeNtfy, setRemoveNtfy] = useState(false)
  const [beat, setBeat] = useState('')
  const [removeBeat, setRemoveBeat] = useState(false)
  const [rotate, setRotate] = useState(false)
  const [secret, setSecret] = useState<string | undefined>()
  const noKey = !settings.canStoreSecrets

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const body: Parameters<typeof update.mutate>[0] = {
      emailEnabled: email,
      webhookUrl: webhook.trim(),
      language,
      rotateWebhookSecret: rotate || undefined,
    }
    if (removeNtfy) body.ntfyUrl = ''
    else if (ntfy.trim() !== '') body.ntfyUrl = ntfy.trim()
    if (removeBeat) body.heartbeatUrl = ''
    else if (beat.trim() !== '') body.heartbeatUrl = beat.trim()
    update.mutate(body, {
      onSuccess: (saved) => {
        setNtfy('')
        setBeat('')
        setRemoveNtfy(false)
        setRemoveBeat(false)
        setRotate(false)
        setSecret(saved.webhookSecret)
        notify(t.adminSaved)
      },
    })
  }

  const stored = (
    set: boolean,
    host: string | undefined,
    remove: boolean,
    setRemove: (v: boolean) => void,
  ) =>
    set ? (
      <div className="mt-1 flex flex-wrap items-center gap-3 text-xs text-[var(--db-text-muted)]">
        <span>{fill(t.alertsStoredAt, { host: host || '…' })}</span>
        <label className="inline-flex items-center gap-1.5">
          <input type="checkbox" checked={remove} onChange={(e) => setRemove(e.target.checked)} />
          {t.alertsRemove}
        </label>
      </div>
    ) : null

  return (
    <form onSubmit={submit} className="max-w-xl space-y-4">
      <p className="text-xs text-[var(--db-text-muted)]">{t.alertsChannelsHint}</p>
      <ErrorNote error={update.error} />
      {noKey ? (
        <p role="status" className="rounded-lg border border-[var(--db-border)] px-3 py-2 text-sm">
          {t.alertsNoKey}
        </p>
      ) : null}
      <label className="flex items-center gap-2 text-sm font-medium">
        <input type="checkbox" checked={email} onChange={(e) => setEmail(e.target.checked)} />
        {t.alertsEmail}
      </label>
      <div>
        <label htmlFor={ids[0]} className="mb-1 block text-sm font-medium">
          {t.alertsWebhookUrl}
        </label>
        <input
          id={ids[0]}
          type="url"
          inputMode="url"
          autoComplete="off"
          className={`${inputClass} w-full`}
          value={webhook}
          disabled={noKey && !settings.webhookUrl}
          onChange={(e) => setWebhook(e.target.value)}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.alertsWebhookHint}</p>
        {settings.webhookSecretSet ? (
          <label className="mt-1 inline-flex items-center gap-1.5 text-xs text-[var(--db-text-muted)]">
            <input type="checkbox" checked={rotate} onChange={(e) => setRotate(e.target.checked)} />
            {t.alertsRotateSecret}
          </label>
        ) : null}
        {secret ? (
          <div
            role="status"
            className="mt-2 rounded-lg border border-[var(--db-border)] px-3 py-2 text-sm"
          >
            <p className="text-xs text-[var(--db-text-muted)]">{t.alertsWebhookSecretNew}</p>
            <code className="block break-all font-mono text-xs">{secret}</code>
          </div>
        ) : null}
      </div>
      <div>
        <label htmlFor={ids[1]} className="mb-1 block text-sm font-medium">
          {t.alertsNtfyUrl}
        </label>
        <input
          id={ids[1]}
          type="url"
          inputMode="url"
          autoComplete="off"
          className={`${inputClass} w-full`}
          value={ntfy}
          disabled={noKey || removeNtfy}
          onChange={(e) => setNtfy(e.target.value)}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.alertsNtfyHint}</p>
        {stored(settings.ntfySet, settings.ntfyHost, removeNtfy, setRemoveNtfy)}
      </div>
      <div>
        <label htmlFor={ids[2]} className="mb-1 block text-sm font-medium">
          {t.alertsHeartbeatUrl}
        </label>
        <input
          id={ids[2]}
          type="url"
          inputMode="url"
          autoComplete="off"
          className={`${inputClass} w-full`}
          value={beat}
          disabled={noKey || removeBeat}
          onChange={(e) => setBeat(e.target.value)}
        />
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.alertsHeartbeatHint}</p>
        {stored(settings.heartbeatSet, settings.heartbeatHost, removeBeat, setRemoveBeat)}
      </div>
      <div>
        <label htmlFor={ids[3]} className="mb-1 block text-sm font-medium">
          {t.alertsLanguage}
        </label>
        <select
          id={ids[3]}
          className={inputClass}
          value={language}
          onChange={(e) => setLanguage(e.target.value as 'en' | 'de')}
        >
          <option value="en">English</option>
          <option value="de">Deutsch</option>
        </select>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
          {t.save}
        </button>
        <button
          type="button"
          className={buttonClass}
          disabled={test.isPending}
          onClick={() => test.mutate()}
        >
          {t.alertsTest}
        </button>
      </div>
      <ErrorNote error={test.error} />
      {test.data ? (
        <ul aria-label={t.alertsTest} className="space-y-1 text-sm">
          {(test.data.results ?? []).length === 0 ? <li>{t.alertsTestNone}</li> : null}
          {(test.data.results ?? []).map((r) => (
            <li key={r.channel} className={r.ok ? '' : 'text-[var(--db-danger)]'}>
              {t[channelLabels[r.channel] ?? 'alertsChannelWebhook']}:{' '}
              {r.ok ? t.alertsTestOk : r.error}
            </li>
          ))}
        </ul>
      ) : null}
    </form>
  )
}

/** The open alerts, the history and where alerts go besides the banner. */
export function AlertsSection() {
  const { t } = useI18n()
  const alerts = useAdminAlerts()
  const channels = useAlertChannels()
  const open = alerts.data?.open ?? []
  const history = alerts.data?.history ?? []

  return (
    <div className="max-w-3xl space-y-8">
      <section aria-labelledby="alerts-open" className="space-y-3">
        <h2 id="alerts-open" className="text-base font-semibold">
          {t.alertsOpenTitle}
        </h2>
        <ErrorNote error={alerts.error} />
        {alerts.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
        ) : open.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.alertsNone}</p>
        ) : (
          <ul className="space-y-2">
            {open.map((a) => (
              <AlertRow key={a.id} alert={a} />
            ))}
          </ul>
        )}
      </section>

      <section aria-labelledby="alerts-channels" className="space-y-3">
        <h2 id="alerts-channels" className="text-base font-semibold">
          {t.alertsChannelsTitle}
        </h2>
        <ErrorNote error={channels.error} />
        {channels.data ? <ChannelsForm settings={channels.data} /> : null}
      </section>

      <section aria-labelledby="alerts-history" className="space-y-3">
        <h2 id="alerts-history" className="text-base font-semibold">
          {t.alertsHistoryTitle}
        </h2>
        {history.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.alertsHistoryEmpty}</p>
        ) : (
          <ul className="space-y-2">
            {history.map((a) => (
              <AlertRow key={a.id} alert={a} history />
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'alerts',
  label: 'alertsSection',
  icon: BellRing,
  order: 6, // right after the scorecard, which it belongs with
  Component: AlertsSection,
}
