import { ArrowLeft, Copy, History, KeyRound, Pencil, Plus, RotateCw, Trash2 } from 'lucide-react'
import { type FormEvent, useMemo, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useTable } from '../lib/api/queries'
import {
  useCreateWebhook,
  useManageWebhook,
  useRedeliverWebhook,
  useWebhookDeliveries,
  useWebhookDelivery,
  useWebhooks,
  WEBHOOK_EVENTS,
  type Webhook,
  type WebhookDelivery,
  type WebhookEvent,
} from '../lib/api/webhooks'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { useCopy } from '../lib/useCopy'
import { Modal } from './Modal'
import { useToast } from './Toast'

const inputClass =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'
const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const quietButton =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const iconButton =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

export function eventLabel(event: string, t: Messages): string {
  switch (event) {
    case 'record.created':
      return t.webhookEventRecordCreated
    case 'record.updated':
      return t.webhookEventRecordUpdated
    case 'record.deleted':
      return t.webhookEventRecordDeleted
    case 'table.changed':
      return t.webhookEventTableChanged
    case 'field.changed':
      return t.webhookEventFieldChanged
    case 'view.changed':
      return t.webhookEventViewChanged
    default:
      return event
  }
}

function statusLabel(status: WebhookDelivery['status'], t: Messages): string {
  switch (status) {
    case 'waiting':
      return t.webhookStatusWaiting
    case 'pending':
      return t.webhookStatusPending
    case 'delivered':
      return t.webhookStatusDelivered
    case 'failed':
      return t.webhookStatusFailed
    case 'cancelled':
      return t.webhookStatusCancelled
  }
}

interface Draft {
  name: string
  url: string
  events: WebhookEvent[]
  tableId: string
  template: string
  enabled: boolean
}

const emptyDraft: Draft = {
  name: '',
  url: 'https://',
  events: ['record.created', 'record.updated', 'record.deleted'],
  tableId: '',
  template: '',
  enabled: true,
}

function draftOf(w: Webhook): Draft {
  return {
    name: w.name,
    url: w.url,
    events: [...w.events],
    tableId: w.tableId ?? '',
    template: w.payloadTemplate,
    enabled: w.enabled,
  }
}

type Screen =
  | { kind: 'list' }
  | { kind: 'edit'; webhook: Webhook | null }
  | { kind: 'log'; webhook: Webhook }

/**
 * The webhooks of a base, for its owners and admins: what each sends where,
 * its signing secret shown once, and the log of its deliveries with their
 * attempts. docs/WEBHOOKS.md describes the requests.
 */
export function WebhooksModal({
  open,
  onClose,
  baseId,
  tables,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  tables: { id: string; name: string }[]
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const webhooks = useWebhooks(baseId, open)
  const create = useCreateWebhook(baseId)
  const manage = useManageWebhook(baseId)
  const [screen, setScreen] = useState<Screen>({ kind: 'list' })
  const [secret, setSecret] = useState<string | null>(null)

  const close = () => {
    setSecret(null)
    setScreen({ kind: 'list' })
    onClose()
  }

  const tableName = (id: string | undefined) =>
    id ? (tables.find((tb) => tb.id === id)?.name ?? '—') : t.webhookAllTables

  // Without a clipboard the secret stays selectable in the field.
  const copySecret = useCopy()
  const copy = async () => {
    if (secret) await copySecret(secret, t.webhookSecretCopied)
  }

  const listError =
    manage.update.error ?? manage.remove.error ?? manage.rotate.error ?? webhooks.error

  return (
    <Modal
      open={open}
      onClose={close}
      title={t.webhooks}
      closeLabel={t.close}
      maxWidthClass="max-w-3xl"
    >
      {secret ? (
        <section
          aria-live="polite"
          className="mb-5 rounded-lg border border-[var(--db-accent)]/40 bg-[var(--db-accent-soft)] p-3"
        >
          <h3 className="text-sm font-semibold">{t.webhookSecretTitle}</h3>
          <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.webhookSecretHint}</p>
          <div className="flex gap-2">
            <input
              readOnly
              aria-label={t.webhookSecretTitle}
              value={secret}
              onFocus={(e) => e.currentTarget.select()}
              className={`${inputClass} font-mono text-xs`}
            />
            <button type="button" onClick={() => void copy()} className={buttonClass}>
              <Copy aria-hidden="true" className="h-3.5 w-3.5" />
              {t.webhookSecretCopy}
            </button>
          </div>
          <button
            type="button"
            onClick={() => setSecret(null)}
            className="mt-2 text-xs font-medium text-[var(--db-text-muted)] hover:underline"
          >
            {t.apiTokenDone}
          </button>
        </section>
      ) : null}

      {screen.kind === 'edit' ? (
        <WebhookForm
          key={screen.webhook?.id ?? 'new'}
          webhook={screen.webhook}
          tables={tables}
          pending={create.isPending || manage.update.isPending}
          error={screen.webhook ? manage.update.error : create.error}
          onCancel={() => setScreen({ kind: 'list' })}
          onSave={(draft) => {
            const common = {
              name: draft.name.trim(),
              url: draft.url.trim(),
              events: draft.events,
              enabled: draft.enabled,
              payloadTemplate: draft.template,
            }
            if (screen.webhook) {
              manage.update.mutate(
                {
                  webhookId: screen.webhook.id,
                  body: draft.tableId
                    ? { ...common, tableId: draft.tableId }
                    : { ...common, clearTable: true },
                },
                {
                  onSuccess: () => {
                    notify(t.webhookSaved)
                    setScreen({ kind: 'list' })
                  },
                },
              )
            } else {
              create.mutate(
                { ...common, tableId: draft.tableId || undefined },
                {
                  onSuccess: (created) => {
                    setSecret(created.secret)
                    setScreen({ kind: 'list' })
                  },
                },
              )
            }
          }}
        />
      ) : screen.kind === 'log' ? (
        <DeliveryLog webhook={screen.webhook} onBack={() => setScreen({ kind: 'list' })} />
      ) : (
        <>
          <div className="mb-3 flex items-start justify-between gap-3">
            <p className="text-sm text-[var(--db-text-muted)]">{t.webhooksSubtitle}</p>
            <button
              type="button"
              className={buttonClass}
              onClick={() => {
                create.reset()
                setScreen({ kind: 'edit', webhook: null })
              }}
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              {t.webhookNew}
            </button>
          </div>
          {listError ? (
            <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
              {describeError(listError)}
            </p>
          ) : null}
          {webhooks.data && webhooks.data.length === 0 ? (
            <p className="text-sm text-[var(--db-text-muted)]">{t.webhookNone}</p>
          ) : null}
          <ul className="divide-y divide-[var(--db-border-subtle)]">
            {(webhooks.data ?? []).map((w) => (
              <li key={w.id} className="py-2.5">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0">
                    <p className="truncate text-sm font-medium">
                      {w.name}
                      {w.enabled ? null : (
                        <span className="ml-1.5 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs font-normal text-[var(--db-text-muted)]">
                          {t.webhookOff}
                        </span>
                      )}
                    </p>
                    <p className="truncate font-mono text-xs text-[var(--db-text-muted)]">
                      {w.url}
                    </p>
                    <p className="truncate text-xs text-[var(--db-text-muted)]">
                      {tableName(w.tableId)} · {w.events.map((e) => eventLabel(e, t)).join(', ')} ·
                      …{w.secretHint}
                    </p>
                    {w.disabledReason ? (
                      <p role="status" className="mt-1 text-xs text-[var(--db-danger)]">
                        {fill(t.webhookDisabledBecause, { reason: w.disabledReason })}
                      </p>
                    ) : null}
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <label className="mr-1 inline-flex items-center gap-1 text-xs">
                      <input
                        type="checkbox"
                        checked={w.enabled}
                        disabled={manage.update.isPending}
                        onChange={(e) =>
                          manage.update.mutate({
                            webhookId: w.id,
                            body: { enabled: e.target.checked },
                          })
                        }
                      />
                      {t.webhookEnabled}
                    </label>
                    <button
                      type="button"
                      className={iconButton}
                      aria-label={fill(t.webhookLogOf, { name: w.name })}
                      title={fill(t.webhookLogOf, { name: w.name })}
                      onClick={() => setScreen({ kind: 'log', webhook: w })}
                    >
                      <History aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      className={iconButton}
                      aria-label={fill(t.webhookEdit, { name: w.name })}
                      title={fill(t.webhookEdit, { name: w.name })}
                      onClick={() => {
                        manage.update.reset()
                        setScreen({ kind: 'edit', webhook: w })
                      }}
                    >
                      <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      className={iconButton}
                      aria-label={fill(t.webhookRotate, { name: w.name })}
                      title={fill(t.webhookRotate, { name: w.name })}
                      disabled={manage.rotate.isPending}
                      onClick={() => {
                        if (!window.confirm(t.webhookRotateConfirm)) return
                        manage.rotate.mutate(w.id, {
                          onSuccess: (rotated) => setSecret(rotated.secret),
                        })
                      }}
                    >
                      <KeyRound aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      className={`${iconButton} hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)]`}
                      aria-label={fill(t.webhookDelete, { name: w.name })}
                      title={fill(t.webhookDelete, { name: w.name })}
                      disabled={manage.remove.isPending}
                      onClick={() => {
                        if (!window.confirm(fill(t.webhookDeleteConfirm, { name: w.name }))) return
                        manage.remove.mutate(w.id, {
                          onSuccess: () => notify(t.webhookDeleted, 'info'),
                        })
                      }}
                    >
                      <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </Modal>
  )
}

function WebhookForm({
  webhook,
  tables,
  pending,
  error,
  onCancel,
  onSave,
}: {
  webhook: Webhook | null
  tables: { id: string; name: string }[]
  pending: boolean
  error: unknown
  onCancel: () => void
  onSave: (draft: Draft) => void
}) {
  const { t } = useI18n()
  const [draft, setDraft] = useState<Draft>(webhook ? draftOf(webhook) : emptyDraft)
  const [formError, setFormError] = useState<string | null>(null)

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (draft.events.length === 0) {
      setFormError(t.webhookNeedsEvent)
      return
    }
    setFormError(null)
    onSave(draft)
  }

  const toggle = (event: WebhookEvent, on: boolean) =>
    setDraft({
      ...draft,
      events: WEBHOOK_EVENTS.filter((e) => (e === event ? on : draft.events.includes(e))),
    })

  const shown = formError ?? (error ? describeError(error) : null)

  return (
    <form onSubmit={submit} className="space-y-3">
      <h3 className="text-sm font-semibold">{webhook ? t.webhookEditTitle : t.webhookNew}</h3>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.webhookName}</span>
          <input
            required
            maxLength={100}
            value={draft.name}
            onChange={(e) => setDraft({ ...draft, name: e.target.value })}
            className={inputClass}
          />
        </label>
        <label className="block text-sm">
          <span className="mb-1 block font-medium">{t.webhookTable}</span>
          <select
            value={draft.tableId}
            onChange={(e) => setDraft({ ...draft, tableId: e.target.value })}
            className={inputClass}
          >
            <option value="">{t.webhookAllTables}</option>
            {tables.map((tb) => (
              <option key={tb.id} value={tb.id}>
                {tb.name}
              </option>
            ))}
          </select>
        </label>
      </div>
      <label className="block text-sm">
        <span className="mb-1 block font-medium">{t.webhookUrl}</span>
        <input
          required
          type="url"
          maxLength={2048}
          value={draft.url}
          onChange={(e) => setDraft({ ...draft, url: e.target.value })}
          className={`${inputClass} font-mono`}
        />
      </label>
      <fieldset>
        <legend className="mb-1 text-sm font-medium">{t.webhookEvents}</legend>
        <div className="grid gap-1 sm:grid-cols-3">
          {WEBHOOK_EVENTS.map((event) => (
            <label key={event} className="inline-flex items-center gap-1.5 text-sm">
              <input
                type="checkbox"
                checked={draft.events.includes(event)}
                onChange={(e) => toggle(event, e.target.checked)}
              />
              {eventLabel(event, t)}
            </label>
          ))}
        </div>
      </fieldset>
      <label className="block text-sm">
        <span className="mb-1 block font-medium">{t.webhookTemplate}</span>
        <span className="mb-1 block text-xs text-[var(--db-text-muted)]">
          {t.webhookTemplateHint}
        </span>
        <textarea
          rows={5}
          maxLength={20000}
          value={draft.template}
          onChange={(e) => setDraft({ ...draft, template: e.target.value })}
          placeholder={'{"text": "{{event}} {{record.id}}"}'}
          className={`${inputClass} font-mono text-xs`}
        />
      </label>
      {draft.tableId ? (
        <details className="text-xs text-[var(--db-text-muted)]">
          <summary className="cursor-pointer">{t.webhookFieldPlaceholders}</summary>
          <FieldPlaceholders tableId={draft.tableId} />
        </details>
      ) : null}
      <label className="inline-flex items-center gap-1.5 text-sm">
        <input
          type="checkbox"
          checked={draft.enabled}
          onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
        />
        {t.webhookEnabled}
      </label>
      {shown ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {shown}
        </p>
      ) : null}
      <div className="flex gap-2">
        <button type="submit" disabled={pending} className={buttonClass}>
          {webhook ? t.webhookSave : t.webhookCreate}
        </button>
        <button type="button" onClick={onCancel} className={quietButton}>
          {t.cancel}
        </button>
      </div>
    </form>
  )
}

/** Lists the placeholder of each field of a table, for a payload template. */
function FieldPlaceholders({ tableId }: { tableId: string }) {
  const table = useTable(tableId)
  if (!table.data) return null
  return (
    <ul className="mt-1 space-y-0.5">
      {(table.data.fields ?? []).map((f) => (
        <li key={f.id}>
          {f.name}: <code className="font-mono">{`{{fields.${f.id}}}`}</code>
        </li>
      ))}
    </ul>
  )
}

function DeliveryLog({ webhook, onBack }: { webhook: Webhook; onBack: () => void }) {
  const { t, locale } = useI18n()
  const deliveries = useWebhookDeliveries(webhook.id)
  const [openId, setOpenId] = useState<string | null>(null)
  const time = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' }),
    [locale],
  )

  return (
    <section>
      <div className="mb-3 flex items-center gap-2">
        <button type="button" onClick={onBack} className={quietButton}>
          <ArrowLeft aria-hidden="true" className="h-3.5 w-3.5" />
          {t.webhooks}
        </button>
        <h3 className="truncate text-sm font-semibold">
          {fill(t.webhookLogOf, { name: webhook.name })}
        </h3>
      </div>
      {deliveries.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(deliveries.error)}
        </p>
      ) : null}
      {deliveries.data && deliveries.data.items.length === 0 ? (
        <p className="text-sm text-[var(--db-text-muted)]">{t.webhookNoDeliveries}</p>
      ) : null}
      <ul className="divide-y divide-[var(--db-border-subtle)]">
        {(deliveries.data?.items ?? []).map((d) => (
          <li key={d.id} className="py-2">
            <button
              type="button"
              aria-expanded={openId === d.id}
              onClick={() => setOpenId(openId === d.id ? null : d.id)}
              className="flex w-full items-center justify-between gap-3 text-left text-sm"
            >
              <span className="min-w-0 truncate">
                <span className="font-medium">{eventLabel(d.event, t)}</span>
                <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                  {time.format(new Date(d.createdAt))}
                </span>
              </span>
              <span
                className={`shrink-0 text-xs ${d.status === 'failed' ? 'text-[var(--db-danger)]' : 'text-[var(--db-text-muted)]'}`}
              >
                {statusLabel(d.status, t)}
                {d.lastStatusCode ? ` · ${d.lastStatusCode}` : ''} ·{' '}
                {fill(t.webhookAttempts, { n: d.attempts })}
              </span>
            </button>
            {openId === d.id ? <DeliveryDetail webhookId={webhook.id} delivery={d} /> : null}
          </li>
        ))}
      </ul>
    </section>
  )
}

function DeliveryDetail({ webhookId, delivery }: { webhookId: string; delivery: WebhookDelivery }) {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const detail = useWebhookDelivery(webhookId, delivery.id)
  const redeliver = useRedeliverWebhook(webhookId)
  const time = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' }),
    [locale],
  )
  const finished = delivery.status !== 'waiting' && delivery.status !== 'pending'

  return (
    <div className="mt-2 space-y-2 rounded-md bg-[var(--db-surface-muted)] p-2 text-xs">
      <p className="font-mono text-[var(--db-text-muted)]">{delivery.id}</p>
      {(detail.data?.attemptLog ?? []).map((a) => (
        <div key={a.attempt} className="space-y-0.5">
          <p>
            <span className={a.success ? '' : 'text-[var(--db-danger)]'}>
              {fill(t.webhookAttemptLine, {
                n: a.attempt,
                time: time.format(new Date(a.startedAt)),
                ms: a.durationMs,
              })}
              {a.statusCode ? ` · HTTP ${a.statusCode}` : ''}
              {a.manual ? ` · ${t.webhookManual}` : ''}
              {a.tlsGroup ? ` · ${fill(t.webhookTlsGroup, { group: a.tlsGroup })}` : ''}
            </span>
          </p>
          {a.error ? <p className="text-[var(--db-danger)]">{a.error}</p> : null}
          {a.response ? (
            <pre className="max-h-24 overflow-auto whitespace-pre-wrap break-all rounded bg-[var(--db-bg)] p-1.5 font-mono">
              {a.response}
            </pre>
          ) : null}
        </div>
      ))}
      {detail.data ? (
        <details>
          <summary className="cursor-pointer">{t.webhookBody}</summary>
          <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all rounded bg-[var(--db-bg)] p-1.5 font-mono">
            {detail.data.body}
          </pre>
        </details>
      ) : null}
      {redeliver.error ? (
        <p role="alert" className="text-[var(--db-danger)]">
          {describeError(redeliver.error)}
        </p>
      ) : null}
      <button
        type="button"
        className={quietButton}
        disabled={!finished || redeliver.isPending}
        onClick={() =>
          redeliver.mutate(delivery.id, { onSuccess: () => notify(t.webhookRedelivering) })
        }
      >
        <RotateCw aria-hidden="true" className="h-3.5 w-3.5" />
        {t.webhookRedeliver}
      </button>
    </div>
  )
}
