import { Link } from '@tanstack/react-router'
import { useEffect } from 'react'
import { AppShell } from '../../components/AppShell'
import { useSession } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'
import { adminSections } from './registry'

/**
 * The admin panel: a sidebar of the registered sections (see registry.ts) and
 * the open section beside it. Only instance admins see it; anybody else gets
 * the same "not found" the server answers with.
 */
export function AdminPage({ sectionId }: { sectionId?: string }) {
  const { t } = useI18n()
  const { session } = useSession()
  const isAdmin = Boolean(session?.user.isAdmin)
  const active = adminSections.find((s) => s.id === sectionId) ?? adminSections[0]

  useEffect(() => {
    document.title = `${t.adminTitle} | ${t.appName}`
  }, [t])

  if (!isAdmin || !active) {
    return (
      <AppShell workspaceId={undefined}>
        <div className="p-8 text-sm text-[var(--db-text-muted)]">{t.adminNotFound}</div>
      </AppShell>
    )
  }
  const Section = active.Component

  return (
    <AppShell workspaceId={undefined}>
      <div className="flex min-h-0 flex-1 flex-col md:flex-row">
        <nav
          aria-label={t.adminNav}
          className="shrink-0 border-b border-[var(--db-border)] bg-[var(--db-surface)] p-2 md:w-56 md:border-r md:border-b-0 md:p-3"
        >
          <h1 className="mb-2 hidden px-2 text-xs font-semibold tracking-wide text-[var(--db-text-muted)] uppercase md:block">
            {t.adminTitle}
          </h1>
          <ul className="flex gap-1 overflow-x-auto md:flex-col">
            {adminSections.map((s) => {
              const Icon = s.icon
              const current = s.id === active.id
              return (
                <li key={s.id}>
                  <Link
                    to="/admin/$section"
                    params={{ section: s.id }}
                    aria-current={current ? 'page' : undefined}
                    className={`flex items-center gap-2 rounded-lg px-2.5 py-1.5 text-sm whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
                      current
                        ? 'bg-[var(--db-surface-hover)] font-medium text-[var(--db-text)]'
                        : 'text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
                    }`}
                  >
                    <Icon aria-hidden="true" className="h-4 w-4" />
                    {t[s.label]}
                  </Link>
                </li>
              )
            })}
          </ul>
        </nav>
        <section
          aria-labelledby="admin-section-title"
          className="min-w-0 flex-1 overflow-y-auto px-4 py-6 md:px-8"
        >
          <h2 id="admin-section-title" className="mb-5 text-lg font-semibold tracking-tight">
            {t[active.label]}
          </h2>
          <Section />
        </section>
      </div>
    </AppShell>
  )
}
