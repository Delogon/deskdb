import { useI18n } from '../lib/i18n'
import type { M7ViewProps } from './m7ViewProps'

/** The settings of a network view, filled by M7-D11. */
export type NetworkSettings = Record<string, never>

/** A network view. M7-D11 builds it; until then it says it is not ready. */
export function NetworkView({ name }: M7ViewProps<NetworkSettings>) {
  const { t } = useI18n()
  return (
    <section aria-label={name} className="p-6 text-sm text-[var(--db-text-muted)]">
      {t.viewNotReady}
    </section>
  )
}

export default NetworkView
