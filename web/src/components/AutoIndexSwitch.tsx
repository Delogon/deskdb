import { useId } from 'react'
import { useAutoIndex, useSetAutoIndex } from '../lib/api/autoIndex'
import { describe as describeError } from '../lib/api/errors'
import { useI18n } from '../lib/i18n'

/**
 * Whether DeskDB builds indexes by itself in this base: its own choice (on or
 * off) or the instance's setting. Changing it needs the schema right.
 */
export function AutoIndexSwitch({ baseId, canChange }: { baseId: string; canChange: boolean }) {
  const { t } = useI18n()
  const id = useId()
  const state = useAutoIndex(baseId)
  const set = useSetAutoIndex(baseId)
  if (!state.data) return null
  const s = state.data
  const value = s.enabled === null ? 'instance' : s.enabled ? 'on' : 'off'
  return (
    <div className="mb-3 flex flex-wrap items-center gap-2 text-xs text-[var(--db-text-muted)]">
      <label htmlFor={id} className="font-medium text-[var(--db-text)]">
        {t.autoIndexLabel}
      </label>
      <select
        id={id}
        value={value}
        disabled={!canChange || set.isPending}
        onChange={(e) => set.mutate(e.target.value === 'instance' ? null : e.target.value === 'on')}
        className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs text-[var(--db-text)]"
      >
        <option value="instance">
          {s.instance ? t.autoIndexInstanceOn : t.autoIndexInstanceOff}
        </option>
        <option value="on">{t.autoIndexOn}</option>
        <option value="off">{t.autoIndexOff}</option>
      </select>
      <span>{t.autoIndexHint}</span>
      {set.error ? (
        <span role="alert" className="text-[var(--db-danger)]">
          {describeError(set.error)}
        </span>
      ) : null}
    </div>
  )
}
