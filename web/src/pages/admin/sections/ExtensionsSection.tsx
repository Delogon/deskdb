import { Puzzle } from 'lucide-react'
import { useToast } from '../../../components/Toast'
import { settingValue, useAdminSettings, useUpdateAdminSettings } from '../../../lib/api/admin'
import { type ExtensionInfo, useAdminExtensions } from '../../../lib/api/adminExtensions'
import { fill, type Messages, useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'
import { ErrorNote, inputClass } from '../shared'

const MODE = 'extensions.vector'

const problemLabels: Record<string, keyof Messages> = {
  not_installed: 'extProblemNotInstalled',
  off: 'extProblemOff',
  too_old: 'extProblemTooOld',
  pending: 'extProblemPending',
  refused: 'extProblemRefused',
  failed: 'extProblemFailed',
  wrong_schema: 'extProblemWrongSchema',
  no_usage: 'extProblemNoUsage',
}

const stateLabels: Record<ExtensionInfo['state'], keyof Messages> = {
  absent: 'extStateAbsent',
  available: 'extStateAvailable',
  ready: 'extStateReady',
}

/** The extension pgvector: whether DeskDB can use it, why not, and what a database administrator runs (M7-D06). */
export function ExtensionsSection() {
  const { t } = useI18n()
  const { notify } = useToast()
  const extensions = useAdminExtensions()
  const settings = useAdminSettings()
  const update = useUpdateAdminSettings()
  if (extensions.isPending)
    return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  if (extensions.error || !extensions.data) return <ErrorNote error={extensions.error} />
  const modeSetting = settings.data?.find((s) => s.key === MODE)
  const mode = settingValue<string>(settings.data, MODE) ?? 'auto'

  return (
    <div className="space-y-6">
      <p className="max-w-2xl text-sm text-[var(--db-text-muted)]">{t.extIntro}</p>
      {extensions.data.map((ext) => (
        <section
          key={ext.name}
          aria-labelledby={`ext-${ext.name}`}
          className="max-w-2xl space-y-3 rounded-xl border border-[var(--db-border)] p-4"
        >
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <h3 id={`ext-${ext.name}`} className="text-sm font-semibold">
              {t.extVectorTitle}
            </h3>
            <span
              className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${ext.usable ? 'bg-[var(--db-surface)] text-[var(--db-text)]' : 'bg-[var(--db-danger-soft)] text-[var(--db-danger)]'}`}
            >
              {ext.usable ? t.extUsable : t[stateLabels[ext.state]]}
            </span>
          </div>
          <p className="text-sm">{t.extEnables}</p>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
            <dt className="text-[var(--db-text-muted)]">{t.extState}</dt>
            <dd>{t[stateLabels[ext.state]]}</dd>
            <dt className="text-[var(--db-text-muted)]">{t.extVersion}</dt>
            <dd>{ext.version || '-'}</dd>
            <dt className="text-[var(--db-text-muted)]">{t.extAvailableVersion}</dt>
            <dd>{ext.availableVersion || '-'}</dd>
            <dt className="text-[var(--db-text-muted)]">{t.extMinVersion}</dt>
            <dd>{ext.minVersion}</dd>
          </dl>
          {ext.problem ? (
            <div role="status" className="space-y-1 text-sm">
              <p className="font-medium">
                {fill(t[problemLabels[ext.problem] ?? 'extProblemFailed'], {
                  version: ext.version || ext.availableVersion,
                  min: ext.minVersion,
                  schema: ext.schema,
                })}
              </p>
              {ext.reason ? (
                <p className="text-[var(--db-text-muted)]">
                  {t.extDetail} {ext.reason}
                </p>
              ) : null}
            </div>
          ) : null}
          {(ext.sql ?? []).length > 0 ? (
            <div className="space-y-1">
              <p className="text-sm font-medium">{t.extSqlTitle}</p>
              <pre
                // biome-ignore lint/a11y/noNoninteractiveTabindex: a scrollable code block must be reachable by keyboard
                tabIndex={0}
                className="overflow-x-auto rounded-lg bg-[var(--db-surface)] p-3 font-mono text-xs"
              >
                {(ext.sql ?? []).join('\n')}
              </pre>
            </div>
          ) : null}
        </section>
      ))}

      <section className="max-w-2xl space-y-2">
        <label className="block text-sm font-medium" htmlFor="ext-mode">
          {t.extModeLabel}
        </label>
        <select
          id="ext-mode"
          className={inputClass}
          value={mode}
          disabled={modeSetting?.locked || update.isPending}
          onChange={(e) =>
            update.mutate({ [MODE]: e.target.value }, { onSuccess: () => notify(t.adminSaved) })
          }
        >
          <option value="auto">{t.extModeAuto}</option>
          <option value="off">{t.extModeOff}</option>
        </select>
        <p className="text-sm text-[var(--db-text-muted)]">{t.extModeHint}</p>
        <ErrorNote error={update.error} />
      </section>
    </div>
  )
}

export const section: AdminSection = {
  id: 'extensions',
  label: 'extSection',
  icon: Puzzle,
  order: 88,
  Component: ExtensionsSection,
}
