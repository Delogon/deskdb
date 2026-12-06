import { useI18n } from '../lib/i18n'
import type { M7ViewProps } from './m7ViewProps'

/** The settings of a chart view, filled by M7-D10. */
export type ChartSettings = Record<string, never>

/** A chart view. M7-D10 builds it; until then it says it is not ready. */
export function ChartView({ name }: M7ViewProps<ChartSettings>) {
  const { t } = useI18n()
  return (
    <section aria-label={name} className="p-6 text-sm text-[var(--db-text-muted)]">
      {t.viewNotReady}
    </section>
  )
}

export default ChartView
