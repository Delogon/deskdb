import { useEffect, useId, useRef, useState } from 'react'
import { useConfirmRecoveryKit, useShowRecoveryKit } from '../lib/api/adminKit'
import { describe as describeError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'
import { buttonClass, ErrorNote, primaryButtonClass } from '../pages/admin/shared'

const FILE_NAME = 'deskdb-recovery-kit.txt'

/** Saves the kit text as a file, in the browser: the key never goes through another request. */
function download(text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = FILE_NAME
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

/** A page of its own that holds only the kit, so that printing needs nothing else on screen. */
function printKit(text: string, title: string) {
  const w = window.open('', '_blank')
  if (!w) return
  w.document.title = title
  const pre = w.document.createElement('pre')
  pre.style.cssText =
    'font:14px/1.5 monospace;white-space:pre-wrap;word-break:break-all;margin:2rem'
  pre.textContent = text
  w.document.body.appendChild(pre)
  w.focus()
  w.print()
}

/**
 * The recovery kit step: shows the kit, offers the file and a printable page,
 * and asks for the check code. onConfirmed runs once the server accepted it.
 * The kit is fetched once, when the step opens, because each showing is audited.
 */
export function RecoveryKit({ onConfirmed }: { onConfirmed: () => void }) {
  const { t } = useI18n()
  const show = useShowRecoveryKit()
  const confirm = useConfirmRecoveryKit()
  const [code, setCode] = useState('')
  const [saved, setSaved] = useState(false)
  const codeId = useId()
  const started = useRef(false)

  useEffect(() => {
    if (started.current) return
    started.current = true
    show.mutate()
  }, [show.mutate])

  const kit = show.data

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await confirm.mutateAsync(code.trim())
      onConfirmed()
    } catch {
      // The error is shown from the mutation state.
    }
  }

  if (show.error) {
    // A kit shown after a long time asks the person to confirm who they are (M5-S11).
    return <ErrorNote error={show.error} onRetry={() => show.mutate()} />
  }
  if (!kit) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>

  return (
    <div className="space-y-4">
      <p className="text-sm">{t.kitIntro}</p>
      <textarea
        readOnly
        rows={12}
        aria-label={t.kitContents}
        value={kit.text}
        className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] p-3 font-mono text-xs"
      />
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          className={primaryButtonClass}
          onClick={() => {
            download(kit.text)
            setSaved(true)
          }}
        >
          {t.kitDownload}
        </button>
        <button
          type="button"
          className={buttonClass}
          onClick={() => {
            printKit(kit.text, t.kitPrintTitle)
            setSaved(true)
          }}
        >
          {t.kitPrint}
        </button>
      </div>
      <form onSubmit={submit} className="space-y-2">
        {confirm.error ? (
          <div role="alert" className="text-sm text-[var(--db-danger)]">
            {describeError(confirm.error)}
          </div>
        ) : null}
        <label htmlFor={codeId} className="block text-sm font-medium">
          {t.kitCheckCode}
        </label>
        <input
          id={codeId}
          type="text"
          required
          autoComplete="off"
          spellCheck={false}
          placeholder="XXXX-XXXX"
          value={code}
          onChange={(e) => setCode(e.target.value)}
          className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 font-mono text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
        />
        <p className="text-xs text-[var(--db-text-muted)]">
          {saved ? t.kitCheckCodeHint : t.kitSaveFirst}
        </p>
        <button type="submit" disabled={confirm.isPending} className={primaryButtonClass}>
          {t.kitConfirm}
        </button>
      </form>
    </div>
  )
}
