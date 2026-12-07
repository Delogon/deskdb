import { type FormEvent, useId, useMemo, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useSession } from '../lib/api/queries'
import { useUpdateWorkspaceTimeZone } from '../lib/api/workspaceTimeZone'
import { useI18n } from '../lib/i18n'
import { usePermissions } from '../lib/permissions'
import { Modal } from './Modal'
import { useToast } from './Toast'

const buttonClass =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

function zoneNames(): string[] {
  try {
    return (Intl as unknown as { supportedValuesOf(key: string): string[] }).supportedValuesOf(
      'timeZone',
    )
  } catch {
    return []
  }
}

/**
 * The time zone a workspace's days begin and end in. Everyone reads it; an
 * owner or admin changes it. Charts already saved keep the zone they were
 * saved with.
 */
export function WorkspaceTimeZoneModal({
  open,
  onClose,
  workspaceId,
}: {
  open: boolean
  onClose: () => void
  workspaceId: string | undefined
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const { can } = usePermissions(workspaceId)
  const id = useId()
  const save = useUpdateWorkspaceTimeZone(workspaceId)
  const current = session?.workspaces?.find((w) => w.id === workspaceId)?.timeZone ?? 'UTC'
  const [value, setValue] = useState<string | undefined>()
  const names = useMemo(zoneNames, [])
  const mayEdit = can('workspace.update')
  const text = value ?? current

  const close = () => {
    setValue(undefined)
    save.reset()
    onClose()
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(text.trim(), {
      onSuccess: () => {
        notify(t.workspaceTimeZoneSaved)
        close()
      },
    })
  }

  return (
    <Modal open={open} onClose={close} title={t.workspaceTimeZoneTitle} closeLabel={t.close}>
      <form onSubmit={submit} className="space-y-4">
        <p className="text-sm text-[var(--db-text-muted)]">{t.workspaceTimeZoneHelp}</p>
        <div>
          <label htmlFor={`${id}-zone`} className="mb-1 block text-sm font-medium">
            {t.chartTimeZone}
          </label>
          <input
            id={`${id}-zone`}
            list={`${id}-zones`}
            value={text}
            disabled={!mayEdit}
            onChange={(e) => setValue(e.target.value)}
            className="w-64 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm"
          />
          <datalist id={`${id}-zones`}>
            {names.map((z) => (
              <option key={z} value={z} />
            ))}
          </datalist>
        </div>
        {!mayEdit ? (
          <p className="text-xs text-[var(--db-text-muted)]">{t.workspaceTimeZoneAdminsOnly}</p>
        ) : null}
        {save.error ? (
          <p role="alert" className="text-sm text-[var(--db-danger,#b42318)]">
            {describeError(save.error)}
          </p>
        ) : null}
        <div className="flex justify-end">
          <button
            type="submit"
            className={buttonClass}
            disabled={!mayEdit || save.isPending || text.trim() === '' || text.trim() === current}
          >
            {t.save}
          </button>
        </div>
      </form>
    </Modal>
  )
}
