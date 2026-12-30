import { Database } from 'lucide-react'
import { lazy, Suspense } from 'react'
import { useI18n } from '../../../lib/i18n'
import type { AdminSection } from '../registry'

// Loaded when opened: the page has a catalogue of its own.
const Page = lazy(() =>
  import('../appDatabases/AppDatabasesPage').then((m) => ({ default: m.AppDatabasesPage })),
)

function AppDatabasesSection() {
  const { t } = useI18n()
  return (
    <Suspense fallback={<p role="status">{t.loading}</p>}>
      <Page />
    </Suspense>
  )
}

export const section: AdminSection = {
  id: 'app-databases',
  label: 'adminSectionAppDatabases',
  icon: Database,
  order: 81, // after Storage (80), before table health (82)
  Component: AppDatabasesSection,
}
