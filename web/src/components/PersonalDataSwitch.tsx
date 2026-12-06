import { describe as describeError } from '../lib/api/errors'
import { useChangeMemberPersonal } from '../lib/api/personalData'
import { fill, useI18n } from '../lib/i18n'
import { useToast } from './Toast'

/**
 * The permission "May see personal data" of one member, switched in the
 * members list. Owners and admins always have it, so the switch is on and
 * cannot be changed for them. The server refuses a change by anyone who may
 * not manage members.
 */
export function PersonalDataSwitch({
  workspaceId,
  userId,
  name,
  memberRole,
  allowed,
  canChange,
}: {
  workspaceId: string | undefined
  userId: string
  name: string
  memberRole: string
  allowed: boolean
  canChange: boolean
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const change = useChangeMemberPersonal(workspaceId)
  const always = memberRole === 'owner' || memberRole === 'admin'
  return (
    <label
      className="flex items-center gap-1.5 text-xs text-[var(--db-text-muted)]"
      title={always ? t.personalMemberAlways : t.personalMemberSwitch}
    >
      <input
        type="checkbox"
        aria-label={fill(t.personalMemberSwitchFor, { name })}
        checked={always || allowed}
        disabled={always || !canChange || change.isPending}
        onChange={(e) =>
          change.mutate(
            { userId, personalData: e.target.checked },
            {
              onSuccess: () => notify(t.personalMemberSaved),
              onError: (error) => notify(describeError(error), 'error'),
            },
          )
        }
      />
      <span>{t.personalMemberSwitch}</span>
    </label>
  )
}
