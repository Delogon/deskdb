// The one time a password is shown: the connection string, the password, the CA
// certificate and examples. Whoever renders this drops the secret when the
// person is done; it cannot be asked for again.
import { Copy, Download } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { describe as describeError } from '../../lib/api/errors'
import { usePostgresCa } from '../../lib/api/pgAccess'
import { saveText } from '../../lib/download'
import { fill } from '../../lib/i18n'
import { useCopy } from '../../lib/useCopy'
import { usePgText } from '../../locales/pgaccess'
import { Button } from '../ui'
import { CA_FILE, snippetsFor } from './snippets'

function CopyBlock({ label, value }: { label: string; value: string }) {
  const p = usePgText()
  const copy = useCopy()
  return (
    <div>
      <div className="mb-1 flex items-center justify-between gap-2">
        <span className="text-xs font-semibold">{label}</span>
        <Button
          variant="quiet"
          aria-label={fill(p.copyLabel, { what: label })}
          onClick={() => void copy(value, p.copied, p.copyFailed)}
        >
          <Copy aria-hidden="true" className="h-3.5 w-3.5" />
          {p.copy}
        </Button>
      </div>
      <pre className="overflow-x-auto rounded-md border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-2.5 text-xs whitespace-pre-wrap break-all">
        <code>{value}</code>
      </pre>
    </div>
  )
}

export function SecretView({
  url,
  password,
  onDone,
}: {
  url: string
  password: string
  onDone: () => void
}) {
  const p = usePgText()
  const ca = usePostgresCa()
  const [tab, setTab] = useState<string>('psql')
  const snippets = snippetsFor(url, Boolean(ca.data))
  const active = snippets.find((s) => s.id === tab) ?? snippets[0]
  // It replaces the form that was just sent: the focus comes along.
  const own = useRef<HTMLElement>(null)
  useEffect(() => own.current?.focus(), [])
  return (
    <section ref={own} tabIndex={-1} aria-label={p.secretTitle} className="space-y-3 text-sm">
      <div role="status" className="rounded-lg bg-[var(--db-accent-soft)] px-3 py-2">
        <p className="font-semibold">{p.secretTitle}</p>
        <p className="text-xs">{p.secretHint}</p>
        <p className="text-xs">{p.secretPending}</p>
      </div>
      <CopyBlock label={p.url} value={url} />
      <CopyBlock label={p.password} value={password} />
      <div>
        <p className="text-xs font-semibold">{p.ca}</p>
        {ca.error ? (
          <p role="alert" className="text-xs text-[var(--db-danger)]">
            {describeError(ca.error)}
          </p>
        ) : ca.data ? (
          <>
            <p className="mb-1.5 text-xs text-[var(--db-text-muted)]">{p.caHint}</p>
            <Button
              variant="quiet"
              onClick={() => saveText(ca.data ?? '', CA_FILE, 'application/x-pem-file')}
            >
              <Download aria-hidden="true" className="h-3.5 w-3.5" />
              {p.caDownload}
            </Button>
          </>
        ) : ca.data === null ? (
          <p className="text-xs text-[var(--db-text-muted)]">{p.caNone}</p>
        ) : null}
      </div>
      <div>
        <p className="mb-1.5 text-xs font-semibold">{p.snippets}</p>
        <div className="mb-2 flex flex-wrap gap-1">
          {snippets.map((s) => (
            <button
              key={s.id}
              type="button"
              aria-pressed={s.id === active?.id}
              onClick={() => setTab(s.id)}
              className="rounded-md px-2 py-1 text-xs hover:bg-[var(--db-surface-hover)] aria-pressed:bg-[var(--db-accent-soft)] aria-pressed:font-semibold focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              {s.label}
            </button>
          ))}
        </div>
        {active ? <CopyBlock label={active.label} value={active.code} /> : null}
        <p className="mt-1.5 text-xs text-[var(--db-text-muted)]">{p.tls}</p>
      </div>
      <div className="flex justify-end">
        <Button onClick={onDone}>{p.done}</Button>
      </div>
    </section>
  )
}
