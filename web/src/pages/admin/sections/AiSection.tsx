import { Sparkles } from 'lucide-react'
import { useId, useState } from 'react'
import { useToast } from '../../../components/Toast'
import {
  type AiSettings,
  useAdminAi,
  useTestAdminAi,
  useUpdateAdminAi,
} from '../../../lib/api/adminAi'
import { fill, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { buttonClass, ErrorNote, inputClass, primaryButtonClass } from '../shared'

function AiForm({ settings }: { settings: AiSettings }) {
  const { t } = useI18n()
  const { notify } = useToast()
  const update = useUpdateAdminAi()
  const test = useTestAdminAi()
  const ids = [useId(), useId(), useId(), useId(), useId()]
  const [endpoint, setEndpoint] = useState(settings.endpoint)
  const [model, setModel] = useState(settings.model)
  const [embeddingModel, setEmbeddingModel] = useState(settings.embeddingModel)
  const [budget, setBudget] = useState(String(settings.monthlyTokenBudget))
  const [redact, setRedact] = useState(settings.redact)
  const [apiKey, setApiKey] = useState('')
  const [removeKey, setRemoveKey] = useState(false)
  const [confirmPrivate, setConfirmPrivate] = useState(settings.privateConfirmed)

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const body: Parameters<typeof update.mutate>[0] = {
      endpoint: endpoint.trim(),
      model: model.trim(),
      embeddingModel: embeddingModel.trim(),
      monthlyTokenBudget: Math.max(0, Number(budget) || 0),
      redact,
      confirmPrivateHost: confirmPrivate,
    }
    if (removeKey) body.apiKey = ''
    else if (apiKey !== '') body.apiKey = apiKey
    update.mutate(body, {
      onSuccess: () => {
        setApiKey('')
        setRemoveKey(false)
        notify(t.adminSaved)
      },
    })
  }

  return (
    <div className="max-w-xl space-y-8">
      <form onSubmit={submit} className="space-y-3">
        <p className="text-xs text-[var(--db-text-muted)]">{t.aiHint}</p>
        <ErrorNote error={update.error} />
        <div>
          <label htmlFor={ids[0]} className="mb-1 block text-sm font-medium">
            {t.aiEndpoint}
          </label>
          <input
            id={ids[0]}
            className={`${inputClass} w-full`}
            placeholder={t.aiEndpointPlaceholder}
            value={endpoint}
            onChange={(e) => setEndpoint(e.target.value)}
          />
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.aiEndpointHint}</p>
        </div>
        {settings.hostPrivate || confirmPrivate ? (
          <label className="flex items-start gap-2 text-sm">
            <input
              type="checkbox"
              className="mt-1"
              checked={confirmPrivate}
              onChange={(e) => setConfirmPrivate(e.target.checked)}
            />
            <span>{fill(t.aiConfirmPrivate, { host: settings.host ?? '' })}</span>
          </label>
        ) : null}
        <div className="flex flex-wrap gap-4">
          <div className="min-w-48 flex-1">
            <label htmlFor={ids[1]} className="mb-1 block text-sm font-medium">
              {t.aiModel}
            </label>
            <input
              id={ids[1]}
              className={`${inputClass} w-full`}
              value={model}
              onChange={(e) => setModel(e.target.value)}
            />
          </div>
          <div className="min-w-48 flex-1">
            <label htmlFor={ids[2]} className="mb-1 block text-sm font-medium">
              {t.aiEmbeddingModel}
            </label>
            <input
              id={ids[2]}
              className={`${inputClass} w-full`}
              value={embeddingModel}
              onChange={(e) => setEmbeddingModel(e.target.value)}
            />
          </div>
        </div>
        <div>
          <label htmlFor={ids[3]} className="mb-1 block text-sm font-medium">
            {t.aiApiKey}
          </label>
          <input
            id={ids[3]}
            type="password"
            autoComplete="new-password"
            className={`${inputClass} w-full`}
            value={apiKey}
            disabled={!settings.canStoreKey || removeKey}
            onChange={(e) => setApiKey(e.target.value)}
          />
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">
            {!settings.canStoreKey ? t.aiNoKey : settings.keySet ? t.aiKeySet : t.aiKeyOptional}
          </p>
          {settings.keySet ? (
            <label className="mt-1 flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={removeKey}
                onChange={(e) => setRemoveKey(e.target.checked)}
              />
              {t.aiKeyRemove}
            </label>
          ) : null}
        </div>
        <div>
          <label htmlFor={ids[4]} className="mb-1 block text-sm font-medium">
            {t.aiBudget}
          </label>
          <input
            id={ids[4]}
            type="number"
            min={0}
            className={`${inputClass} w-48`}
            value={budget}
            onChange={(e) => setBudget(e.target.value)}
          />
          <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.aiBudgetHint}</p>
        </div>
        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            className="mt-1"
            checked={redact}
            onChange={(e) => setRedact(e.target.checked)}
          />
          <span>{t.aiRedact}</span>
        </label>
        <button type="submit" className={primaryButtonClass} disabled={update.isPending}>
          {t.save}
        </button>
      </form>

      <div className="space-y-3">
        <h3 className="text-sm font-semibold">{t.aiTest}</h3>
        <p className="text-xs text-[var(--db-text-muted)]">{t.aiTestHint}</p>
        <ErrorNote error={test.error} />
        <button
          type="button"
          className={buttonClass}
          disabled={test.isPending || !settings.configured}
          onClick={() => test.mutate()}
        >
          {t.aiTestRun}
        </button>
        {test.data ? (
          <p role="status" className="text-sm">
            {test.data.ok
              ? fill(t.aiTestOk, { ms: test.data.latencyMs })
              : fill(t.aiTestFailed, { error: test.data.error ?? '' })}
          </p>
        ) : null}
      </div>
    </div>
  )
}

/** The AI provider: endpoint, models, key, budget and redaction. */
export function AiSection() {
  const { t } = useI18n()
  const ai = useAdminAi()
  if (ai.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (ai.error || !ai.data) return <ErrorNote error={ai.error} />
  return <AiForm key={JSON.stringify(ai.data)} settings={ai.data} />
}

export const section: AdminSection = {
  id: 'ai',
  label: 'aiSectionTitle',
  icon: Sparkles,
  order: 75,
  Component: AiSection,
}
