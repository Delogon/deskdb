import { useToast } from '../../../components/Toast'
import { useLogLevels, useSetLogLevels } from '../../../lib/api/adminOps'
import { fill, useI18n } from '../../../lib/i18n'
import { ErrorNote, inputClass } from '../shared'

const LEVELS = ['debug', 'info', 'warn', 'error'] as const

/** The global log level and one per module, until the next restart. */
export function SystemLogLevels() {
  const { t } = useI18n()
  const { notify } = useToast()
  const levels = useLogLevels()
  const set = useSetLogLevels()
  const done = { onSuccess: () => notify(t.adminSaved) }
  if (levels.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (levels.error || !levels.data) return <ErrorNote error={levels.error} />
  const state = levels.data

  return (
    <section className="space-y-3">
      <div>
        <h3 className="text-sm font-semibold">{t.opsLogTitle}</h3>
        <p className="text-xs text-[var(--db-text-muted)]">{t.opsLogHint}</p>
      </div>
      <ErrorNote error={set.error} />
      <div className="overflow-x-auto rounded-xl border border-[var(--db-border)]">
        <table className="w-full text-left text-sm">
          <caption className="sr-only">{t.opsLogTitle}</caption>
          <thead className="bg-[var(--db-surface)] text-xs text-[var(--db-text-muted)]">
            <tr>
              <th scope="col" className="px-3 py-2 font-medium">
                {t.opsLogModule}
              </th>
              <th scope="col" className="px-3 py-2 font-medium">
                {t.opsLogLevel}
              </th>
            </tr>
          </thead>
          <tbody>
            <tr className="border-t border-[var(--db-border-subtle)]">
              <th scope="row" className="px-3 py-2 font-medium">
                {t.opsLogGlobal}
                <span className="ml-2 text-xs font-normal text-[var(--db-text-muted)]">
                  {fill(t.opsLogStart, { level: state.start })}
                </span>
              </th>
              <td className="px-3 py-2">
                <select
                  aria-label={t.opsLogGlobal}
                  className={inputClass}
                  value={state.global}
                  disabled={set.isPending}
                  onChange={(e) =>
                    set.mutate({ global: e.target.value as (typeof LEVELS)[number] }, done)
                  }
                >
                  {LEVELS.map((l) => (
                    <option key={l} value={l}>
                      {l}
                    </option>
                  ))}
                </select>
              </td>
            </tr>
            {(state.modules ?? []).map((m) => (
              <tr key={m.name} className="border-t border-[var(--db-border-subtle)]">
                <th scope="row" className="px-3 py-2 font-mono text-xs font-medium">
                  {m.name}
                </th>
                <td className="px-3 py-2">
                  <select
                    aria-label={m.name}
                    className={inputClass}
                    value={m.own ? m.level : ''}
                    disabled={set.isPending}
                    onChange={(e) => set.mutate({ modules: { [m.name]: e.target.value } }, done)}
                  >
                    <option value="">
                      {t.opsLogFollow} ({m.own ? state.global : m.level})
                    </option>
                    {LEVELS.map((l) => (
                      <option key={l} value={l}>
                        {l}
                      </option>
                    ))}
                  </select>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
