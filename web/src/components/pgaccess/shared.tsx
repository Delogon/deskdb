// Small parts of the Postgres access panel and the admin page.
import { ExternalLink } from 'lucide-react'
import { type ReactNode, useLayoutEffect, useRef } from 'react'
import { usePgText } from '../../locales/pgaccess'
import { Button } from '../ui'

export const DOCS_URL = 'https://github.com/Delogon/deskdb/blob/main/docs/POSTGRES.md'

export function DocsLink({ anchor = '', children }: { anchor?: string; children: ReactNode }) {
  return (
    <a
      href={`${DOCS_URL}${anchor}`}
      target="_blank"
      rel="noreferrer"
      className="inline-flex items-center gap-1 text-[var(--db-accent)] underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
    >
      {children}
      <ExternalLink aria-hidden="true" className="h-3 w-3" />
    </a>
  )
}

/** A question before a step that ends something. */
export function Confirm({
  question,
  pending,
  onYes,
  onNo,
}: {
  question: string
  pending: boolean
  onYes: () => void
  onNo: () => void
}) {
  const p = usePgText()
  const box = useRef<HTMLDivElement>(null)
  // The focus moves to the harmless answer, and back to what asked afterwards.
  useLayoutEffect(() => {
    const own = box.current
    const opener = document.activeElement
    own?.querySelector<HTMLElement>('[data-confirm-no]')?.focus()
    return () => {
      const held = own?.contains(document.activeElement) || document.activeElement === document.body
      if (held && opener instanceof HTMLElement && opener.isConnected) opener.focus()
    }
  }, [])
  return (
    <div
      ref={box}
      role="alert"
      className="mt-2 space-y-2 rounded-md border border-[var(--db-border)] p-2.5"
    >
      <p className="text-xs">{question}</p>
      <div className="flex flex-wrap gap-2">
        <Button
          variant="danger"
          aria-disabled={pending || undefined}
          onClick={() => {
            if (!pending) onYes()
          }}
        >
          {p.confirm}
        </Button>
        <Button data-confirm-no variant="quiet" onClick={onNo}>
          {p.cancel}
        </Button>
      </div>
    </div>
  )
}

const tones = {
  good: 'bg-[var(--db-accent-soft)] text-[var(--db-text)]',
  quiet: 'bg-[var(--db-surface-muted)] text-[var(--db-text-muted)]',
  bad: 'bg-[var(--db-danger-soft)] text-[var(--db-danger)]',
}

export function Badge({ tone, children }: { tone: keyof typeof tones; children: ReactNode }) {
  return (
    <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${tones[tone]}`}>
      {children}
    </span>
  )
}
