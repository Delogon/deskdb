import { Sparkles } from 'lucide-react'
import { type FormEvent, type ReactNode, useState } from 'react'
import { type AiFeature, noticeSeen, rememberNotice, useAiNotice } from '../lib/api/aiSuggest'
import { ApiError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'

const control =
  'min-w-0 flex-1 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1.5 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const button =
  'inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

interface AiPromptBoxProps {
  tableId?: string
  feature: AiFeature
  /** The button that opens the box. */
  label: string
  placeholder: string
  /** Asks the model. A problem the person can read is thrown as an ApiError. */
  onAsk: (text: string) => Promise<void>
  /** What the answer looks like, shown under the box. */
  children?: ReactNode
}

/**
 * The "describe it" entry point of a filter or a formula. It stays hidden
 * while AI is not available for the table. The first time in a workspace, and
 * whenever what is sent changes, it shows what leaves the instance and waits
 * for the person to go on.
 */
export function AiPromptBox({
  tableId,
  feature,
  label,
  placeholder,
  onAsk,
  children,
}: AiPromptBoxProps) {
  const { t } = useI18n()
  const notice = useAiNotice(tableId, feature)
  const [open, setOpen] = useState(false)
  const [confirmed, setConfirmed] = useState(false)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  if (!notice) return null

  const mustConfirm = open && !confirmed && !noticeSeen(notice)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!text.trim() || busy) return
    setBusy(true)
    setProblem('')
    try {
      await onAsk(text.trim())
    } catch (error) {
      setProblem(error instanceof ApiError ? error.message : t.aiSuggestUnavailable)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-2">
      <button
        type="button"
        className={button}
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
      >
        <Sparkles size={14} aria-hidden="true" />
        {label}
      </button>
      {mustConfirm ? (
        <section
          aria-label={t.aiSuggestNoticeTitle}
          className="space-y-2 rounded-lg border border-[var(--db-border)] p-2 text-xs"
        >
          <p className="font-medium">{t.aiSuggestNoticeTitle}</p>
          <ul className="list-disc space-y-0.5 pl-4 text-[var(--db-text-muted)]">
            {(notice.sends ?? []).map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
          <div className="flex gap-2">
            <button
              type="button"
              className={button}
              onClick={() => {
                rememberNotice(notice)
                setConfirmed(true)
              }}
            >
              {t.aiSuggestNoticeContinue}
            </button>
            <button type="button" className={button} onClick={() => setOpen(false)}>
              {t.aiSuggestNoticeCancel}
            </button>
          </div>
        </section>
      ) : null}
      {open && !mustConfirm ? (
        <form className="flex items-center gap-1.5" onSubmit={submit}>
          <input
            aria-label={label}
            className={control}
            value={text}
            maxLength={1000}
            placeholder={placeholder}
            onChange={(e) => setText(e.target.value)}
          />
          <button type="submit" className={button} disabled={busy || !text.trim()}>
            {busy ? t.aiSuggestWorking : t.aiSuggestAsk}
          </button>
        </form>
      ) : null}
      {problem ? (
        <p role="alert" className="text-xs text-red-600">
          {problem}
        </p>
      ) : null}
      {open && !mustConfirm ? children : null}
    </div>
  )
}
