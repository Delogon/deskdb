import { useI18n } from '../lib/i18n'
import type { M7ViewProps } from './m7ViewProps'

/** The settings of a tree view, filled by M7-D11. */
export type TreeSettings = Record<string, never>

/** A tree view. M7-D11 builds it; until then it says it is not ready. */
export function TreeView({ name }: M7ViewProps<TreeSettings>) {
  const { t } = useI18n()
  return (
    <section aria-label={name} className="p-6 text-sm text-[var(--db-text-muted)]">
      {t.viewNotReady}
    </section>
  )
}

export default TreeView
