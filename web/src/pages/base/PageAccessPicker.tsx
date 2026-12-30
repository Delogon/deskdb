import { useId, useState } from 'react'
import { Field, Select } from '../../components/ui'
import { describe as describeError } from '../../lib/api/errors'
import { type PageAccess, type PageRole, usePageAccess } from '../../lib/api/pageList'
import type { Page } from '../../lib/api/pages'
import { useBase, useSession } from '../../lib/api/queries'
import { usePermissionsIn } from '../../lib/permissions'
import { usePageText } from '../../locales/pages'
import { SoftButton } from './editor/SoftButton'

const roles: PageRole[] = ['editor', 'commenter', 'viewer']

/**
 * Who sees a page. The choice is applied with its button, because arrow keys
 * go through the choices; a role is saved at once. People who may not change
 * it see what it is.
 */
export function PageAccessPicker({
  page,
}: {
  page: Pick<Page, 'id' | 'baseId' | 'access' | 'roles' | 'createdBy'>
}) {
  const text = usePageText()
  const legendId = useId()
  const { session } = useSession()
  const base = useBase(page.baseId).data
  const permissions = usePermissionsIn(base?.workspaceId, base)
  const save = usePageAccess(page.baseId, page.id)

  const allowed = permissions.can('page.access')
  const isCreator = Boolean(session) && page.createdBy === session?.user.id
  // What is being saved shows at once.
  const access: PageAccess = (save.isPending && save.variables?.access) || page.access
  const chosen = ((save.isPending && save.variables?.roles) || page.roles) ?? []
  // Nobody takes away their own sight of a page.
  const own = isCreator ? undefined : roles.find((role) => role === permissions.role)

  const [picked, setPicked] = useState<PageAccess>()
  const unchanged = picked === undefined || picked === access
  const apply = () => {
    if (unchanged || save.isPending) return
    save.mutate(
      picked === 'roles' ? { access: picked, roles: [own ?? 'editor'] } : { access: picked },
    )
    setPicked(undefined)
  }
  const toggle = (role: PageRole, on: boolean) =>
    !save.isPending &&
    save.mutate({
      access: 'roles',
      roles: roles.filter((r) => (r === role ? on : chosen.includes(r))),
    })

  const names = {
    editor: text.pagesEditors,
    commenter: text.pagesCommenters,
    viewer: text.pagesViewers,
  }

  return (
    <div className="space-y-2">
      <Field label={text.pagesAccess}>
        <Select
          value={picked ?? access}
          disabled={!allowed}
          onChange={(event) => setPicked(event.target.value as PageAccess)}
          onKeyDown={(event) => event.key === 'Enter' && apply()}
        >
          <option value="base">{text.pagesAccessBase}</option>
          <option value="roles">{text.pagesAccessRoles}</option>
          {isCreator || access === 'draft' ? (
            <option value="draft">{text.pagesAccessDraft}</option>
          ) : null}
        </Select>
      </Field>
      {allowed ? (
        <SoftButton variant="quiet" off={unchanged || save.isPending} onClick={apply}>
          {text.pagesAccessApply}
        </SoftButton>
      ) : null}
      {access === 'roles' ? (
        <fieldset aria-describedby={legendId} className="space-y-1">
          <legend className="text-xs font-medium">{text.pagesRoles}</legend>
          {roles.map((role) => {
            const on = chosen.includes(role)
            return (
              <label key={role} className="flex min-h-7 items-center gap-2 text-sm max-sm:min-h-11">
                <input
                  type="checkbox"
                  checked={on}
                  disabled={!allowed || (on && (chosen.length === 1 || role === own))}
                  aria-disabled={save.isPending || undefined}
                  onChange={(event) => toggle(role, event.target.checked)}
                />
                {names[role]}
              </label>
            )
          })}
          <p id={legendId} className="text-xs text-[var(--db-text-muted)]">
            {text.pagesAlways}
          </p>
        </fieldset>
      ) : null}
      {save.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(save.error)}
        </p>
      ) : null}
    </div>
  )
}
