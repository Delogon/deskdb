import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useSession } from '../lib/api/queries'
import { useUpdateWorkspaceAi, useWorkspaceAi } from '../lib/api/workspaceAi'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { useToast } from './Toast'

const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/**
 * AI in a workspace. Everyone reads where requests would go; an owner turns
 * AI on, sets the workspace's own budget, and decides whether personal data
 * may be sent to the provider. That last switch is off by default and asks
 * for the provider's host to be confirmed: the dialog says whether it is on
 * this network or a hosted service, and that the owner is responsible for
 * having a reason to send it.
 */
export function WorkspaceAiModal({
  open,
  onClose,
  workspaceId,
}: {
  open: boolean
  onClose: () => void
  workspaceId: string | undefined
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const ids = useId()
  const state = useWorkspaceAi(workspaceId, open)
  const save = useUpdateWorkspaceAi(workspaceId)
  const owner = session?.workspaces?.find((w) => w.id === workspaceId)?.role === 'owner'
  const [enabled, setEnabled] = useState<boolean | undefined>()
  const [budget, setBudget] = useState<string | undefined>()
  const [personal, setPersonal] = useState<boolean | undefined>()
  const [confirmed, setConfirmed] = useState(false)

  const data = state.data
  const on = enabled ?? data?.enabled ?? false
  const budgetText = budget ?? String(data?.monthlyTokenBudget ?? 0)
  const personalOn = personal ?? data?.personalData ?? false
  const switchingOn = personalOn && !data?.personalData
  const noProvider = data !== undefined && !data.available

  const close = () => {
    setEnabled(undefined)
    setBudget(undefined)
    setPersonal(undefined)
    setConfirmed(false)
    save.reset()
    onClose()
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!data) return
    const tokens = Math.max(0, Math.floor(Number(budgetText) || 0))
    save.mutate(
      {
        enabled: on,
        monthlyTokenBudget: tokens,
        ...(personalOn !== data.personalData
          ? { personalData: personalOn, personalDataHost: data.host ?? '' }
          : {}),
      },
      {
        onSuccess: () => {
          notify(t.workspaceAiSaved)
          close()
        },
      },
    )
  }

  return (
    <Modal open={open} onClose={close} title={t.workspaceAiTitle} closeLabel={t.close}>
      {!data ? (
        <p className="text-sm text-[var(--db-text-muted)]">
          {state.error ? describeError(state.error) : t.loading}
        </p>
      ) : (
        <form onSubmit={submit} className="space-y-4">
          <p className="text-sm text-[var(--db-text-muted)]">
            {noProvider
              ? t.workspaceAiNoProvider
              : fill(t.workspaceAiWhere, { host: data.host ?? '' })}
          </p>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={on}
              disabled={!owner}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            {t.workspaceAiEnabled}
          </label>
          <div>
            <label htmlFor={`${ids}-budget`} className="mb-1 block text-sm font-medium">
              {t.workspaceAiBudget}
            </label>
            <input
              id={`${ids}-budget`}
              type="number"
              min={0}
              value={budgetText}
              disabled={!owner}
              onChange={(e) => setBudget(e.target.value)}
              className="w-48 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm"
            />
            <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.workspaceAiBudgetHint}</p>
          </div>
          {data.meaningSearchesPerMinute ? (
            <p className="text-sm text-[var(--db-text-muted)]">
              {fill(t.workspaceAiMeaningLimit, { n: String(data.meaningSearchesPerMinute) })}
            </p>
          ) : null}

          <fieldset className="space-y-2 rounded-lg border border-[var(--db-border)] p-3">
            <legend className="px-1 text-sm font-medium">{t.workspaceAiPersonalTitle}</legend>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={personalOn}
                disabled={!owner || noProvider}
                onChange={(e) => {
                  setPersonal(e.target.checked)
                  setConfirmed(false)
                }}
              />
              {t.workspaceAiPersonal}
            </label>
            <p className="text-xs text-[var(--db-text-muted)]">{t.workspaceAiPersonalHint}</p>
            {switchingOn && data.host ? (
              <div role="alert" className="space-y-2 text-sm">
                <p className="font-medium">
                  {fill(data.hostLocal ? t.workspaceAiHostLocal : t.workspaceAiHostHosted, {
                    host: data.host,
                  })}
                </p>
                <p className="text-xs text-[var(--db-text-muted)]">{t.workspaceAiResponsibility}</p>
                <label className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={confirmed}
                    onChange={(e) => setConfirmed(e.target.checked)}
                  />
                  {fill(t.workspaceAiConfirm, { host: data.host })}
                </label>
              </div>
            ) : null}
          </fieldset>

          {save.error ? (
            <p role="alert" className="text-sm text-[var(--db-danger)]">
              {describeError(save.error)}
            </p>
          ) : null}
          {owner ? (
            <button
              type="submit"
              disabled={save.isPending || (switchingOn && !confirmed)}
              className={buttonClass}
            >
              {t.save}
            </button>
          ) : (
            <p className="text-xs text-[var(--db-text-muted)]">{t.workspaceAiOwnersOnly}</p>
          )}
        </form>
      )}
    </Modal>
  )
}
