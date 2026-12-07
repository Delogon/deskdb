import { type FormEvent, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { View } from '../lib/api/queries'
import { usePublishViewLink, useRevokeViewLink } from '../lib/api/viewLinks'
import { useI18n } from '../lib/i18n'
import { useCopy } from '../lib/useCopy'
import { Modal } from './Modal'
import { useToast } from './Toast'

/** What the dialog is for: publishing a view's public link, or revoking it. */
export interface LinkAction {
  kind: 'publish' | 'revoke'
  view: View
}

const button =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/**
 * Publishes or revokes the public link of a view. A published link is copied
 * and also shown, so that it can be copied by hand when the clipboard is not
 * available.
 */
export function PublishLinkDialog({
  action,
  onClose,
}: {
  action: LinkAction | undefined
  onClose: () => void
}) {
  const { t } = useI18n()
  return (
    <Modal
      open={action !== undefined}
      onClose={onClose}
      closeLabel={t.close}
      title={
        action?.kind === 'revoke'
          ? t.viewLinkRevokeTitle
          : action?.view.kind === 'form'
            ? t.viewFormPublishTitle
            : t.viewLinkPublishTitle
      }
    >
      {action?.kind === 'publish' ? (
        <PublishForm key={action.view.id} view={action.view} onClose={onClose} />
      ) : action ? (
        <RevokeForm key={action.view.id} view={action.view} onClose={onClose} />
      ) : null}
    </Modal>
  )
}

function PublishForm({ view, onClose }: { view: View; onClose: () => void }) {
  const { t } = useI18n()
  const copy = useCopy()
  const publish = usePublishViewLink()
  const isForm = view.kind === 'form'
  const [requireSignIn, setRequireSignIn] = useState(false)
  const [cap, setCap] = useState('')
  const [password, setPassword] = useState('')
  const [origins, setOrigins] = useState('')
  const [problem, setProblem] = useState<string>()
  const [link, setLink] = useState<string>()

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setProblem(undefined)
    const responseCap = cap.trim() ? Number(cap) : undefined
    if (responseCap !== undefined && (!Number.isInteger(responseCap) || responseCap < 1)) {
      setProblem(t.viewFormResponseCapInvalid)
      return
    }
    try {
      const address = await publish.mutateAsync(
        isForm
          ? { kind: 'form', viewId: view.id, requireSignIn, responseCap }
          : {
              kind: 'link',
              viewId: view.id,
              password,
              embedOrigins: origins
                .split(',')
                .map((origin) => origin.trim())
                .filter(Boolean),
            },
      )
      setLink(address)
      await copy(address, isForm ? t.viewFormPublished : t.viewLinkPublished)
    } catch (error) {
      setProblem(describeError(error))
    }
  }

  const failure = problem ? (
    <p role="alert" className="text-sm text-[var(--db-danger)]">
      {problem}
    </p>
  ) : null

  if (link) {
    return (
      <div className="space-y-4">
        <label className="block text-sm">
          {t.viewLinkAddress}
          <input className={control} readOnly value={link} onFocus={(e) => e.target.select()} />
        </label>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            className={button}
            onClick={() => void copy(link, isForm ? t.viewFormPublished : t.viewLinkPublished)}
          >
            {t.viewLinkCopy}
          </button>
          <button type="button" className={button} onClick={onClose}>
            {t.close}
          </button>
        </div>
      </div>
    )
  }

  return (
    <form onSubmit={submit} className="space-y-4">
      {failure}
      <p className="text-sm">{t.viewLinkReplaces}</p>
      {isForm ? (
        <>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={requireSignIn}
              onChange={(event) => setRequireSignIn(event.target.checked)}
            />
            {t.viewFormRequireSignIn}
          </label>
          <label className="block text-sm">
            {t.viewFormResponseCap}
            <input
              className={control}
              inputMode="numeric"
              value={cap}
              onChange={(event) => setCap(event.target.value)}
              aria-describedby="view-form-cap-help"
            />
            <span id="view-form-cap-help" className="text-xs text-[var(--db-text-muted)]">
              {t.viewFormResponseCapHelp}
            </span>
          </label>
        </>
      ) : (
        <>
          <label className="block text-sm">
            {t.viewLinkPassword}
            <input
              className={control}
              type="password"
              autoComplete="new-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
            />
          </label>
          <label className="block text-sm">
            {t.viewLinkOrigins}
            <input
              className={control}
              value={origins}
              onChange={(event) => setOrigins(event.target.value)}
              aria-describedby="view-link-origins-help"
            />
            <span id="view-link-origins-help" className="text-xs text-[var(--db-text-muted)]">
              {t.viewLinkOriginsHelp}
            </span>
          </label>
        </>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className={button} onClick={onClose}>
          {t.cancel}
        </button>
        <button
          type="submit"
          className={`${button} bg-[var(--db-accent-soft)] font-medium`}
          disabled={publish.isPending}
        >
          {t.viewLinkPublish}
        </button>
      </div>
    </form>
  )
}

function RevokeForm({ view, onClose }: { view: View; onClose: () => void }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const revoke = useRevokeViewLink()
  const [problem, setProblem] = useState<string>()

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setProblem(undefined)
    try {
      await revoke.mutateAsync({ viewId: view.id, form: view.kind === 'form' })
      notify(t.viewLinkRevoked)
      onClose()
    } catch (error) {
      setProblem(describeError(error))
    }
  }

  return (
    <form onSubmit={submit} className="space-y-4">
      {problem ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {problem}
        </p>
      ) : null}
      <p className="text-sm">{t.viewLinkRevokePrompt}</p>
      <div className="flex justify-end gap-2">
        <button type="button" className={button} onClick={onClose}>
          {t.cancel}
        </button>
        <button
          type="submit"
          className={`${button} bg-[var(--db-accent-soft)] font-medium`}
          disabled={revoke.isPending}
        >
          {t.viewLinkRevoke}
        </button>
      </div>
    </form>
  )
}
