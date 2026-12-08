import { CheckCircle2, X } from 'lucide-react'
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useI18n } from '../lib/i18n'

export interface ToastItem {
  id: number
  message: string
  tone: 'info' | 'success' | 'error'
}

interface ToastContextValue {
  notify: (message: string, tone?: ToastItem['tone']) => void
  /** Removes every toast on screen, e.g. when the page moves on to another step. */
  clear: () => void
}

const ToastContext = createContext<ToastContextValue>({
  notify: () => {},
  clear: () => {},
})

export function ToastProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n()
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const nextId = useRef(1)

  const dismiss = useCallback((id: number) => {
    setToasts((prev) => prev.filter((item) => item.id !== id))
  }, [])

  const notify = useCallback(
    (message: string, tone: ToastItem['tone'] = 'success') => {
      const id = nextId.current
      nextId.current += 1
      setToasts((prev) => [...prev.slice(-2), { id, message, tone }])
      window.setTimeout(() => dismiss(id), 3600)
    },
    [dismiss],
  )

  const clear = useCallback(() => setToasts([]), [])
  const value = useMemo(() => ({ notify, clear }), [notify, clear])

  return (
    <ToastContext.Provider value={value}>
      {children}
      <div
        aria-live="polite"
        aria-atomic="false"
        className="pointer-events-none fixed right-4 bottom-10 z-50 flex max-w-sm flex-col gap-2"
      >
        {toasts.map((toast) => (
          <output
            key={toast.id}
            className={`pointer-events-auto flex items-center gap-2.5 rounded-lg border px-3.5 py-2.5 text-xs font-medium shadow-lg ${
              toast.tone === 'error'
                ? 'border-[var(--db-danger)]/35 bg-[var(--db-danger-soft)] text-[var(--db-danger)]'
                : 'border-[var(--db-border)] bg-[var(--db-surface-elevated)] text-[var(--db-text)]'
            }`}
          >
            {toast.tone === 'success' ? (
              <CheckCircle2
                aria-hidden="true"
                className="h-4 w-4 shrink-0 text-[var(--db-success)]"
              />
            ) : null}
            <span className="flex-1">{toast.message}</span>
            <button
              type="button"
              onClick={() => dismiss(toast.id)}
              aria-label={t.toastDismiss}
              className="inline-flex h-5 w-5 items-center justify-center rounded text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            >
              <X aria-hidden="true" className="h-3.5 w-3.5" />
            </button>
          </output>
        ))}
      </div>
    </ToastContext.Provider>
  )
}

export function useToast(): ToastContextValue {
  return useContext(ToastContext)
}
