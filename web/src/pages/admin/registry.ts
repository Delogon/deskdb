import type { LucideIcon } from 'lucide-react'
import type { ComponentType } from 'react'
import type { Messages } from '../../lib/i18n'

/**
 * The admin panel's section registry.
 *
 * To add a section (backups, jobs, the scorecard, ...) add ONE file to
 * `sections/`, named `<Name>Section.tsx`, that exports `section`:
 *
 *   export const section: AdminSection = {
 *     id: 'backups',            // the address: /admin/backups
 *     label: 'adminSectionBackups', // a key of the i18n catalogues
 *     icon: HardDrive,
 *     order: 50,                // the sidebar sorts by this; the built-in sections use 10..40
 *     Component: BackupsSection,
 *   }
 *
 * The registry finds it by the file name, so no shared file needs a line.
 * The component renders the body of the page; the layout draws the sidebar and
 * the heading. Its data comes from `/api/v1/admin/...` routes registered with
 * `admin.Operation` and `admin.Guard` on the server, which keep the section
 * from non-admins.
 */
export interface AdminSection {
  id: string
  label: keyof Messages
  icon: LucideIcon
  order: number
  Component: ComponentType
}

const modules = import.meta.glob<{ section: AdminSection }>('./sections/*Section.tsx', {
  eager: true,
})

/** Every section, in sidebar order. */
export const adminSections: readonly AdminSection[] = Object.values(modules)
  .map((m) => m.section)
  .filter((s): s is AdminSection => Boolean(s))
  .sort((a, b) => a.order - b.order || a.id.localeCompare(b.id))
