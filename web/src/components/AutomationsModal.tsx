import { History, Pencil, Plus, Trash2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { type Automation, useAutomations, useManageAutomation } from '../lib/api/automations'
import { describe as describeError } from '../lib/api/errors'
import type { TableOverview } from '../lib/api/generated'
import { fill, useI18n } from '../lib/i18n'

export { actionLabel, triggerLabel } from './automations/shared'

import { AutomationBuilder } from './automations/AutomationBuilder'
import { RunHistory } from './automations/Runs'
import { buttonClass, iconButton, triggerLabel } from './automations/shared'
import { Modal } from './Modal'
import { useToast } from './Toast'

type Screen =
  | { kind: 'list' }
  | { kind: 'edit'; automation: Automation | null }
  | { kind: 'runs'; automation: Automation }

/**
 * The automations of a base, for the members who may manage them: a list,
 * a visual builder (trigger, conditions with the filter editor, ordered
 * steps whose values refer to the trigger and earlier steps, test runs) and
 * the run history with each step's details. docs/AUTOMATIONS.md describes
 * what runs.
 */
export function AutomationsModal({
  open,
  onClose,
  baseId,
  workspaceId,
  tables,
  focusId,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  workspaceId: string | undefined
  tables: readonly TableOverview[]
  /** An automation to open at once, as a notification link asks. */
  focusId?: string
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const automations = useAutomations(baseId, open)
  const manage = useManageAutomation(baseId)
  const [screen, setScreen] = useState<Screen>({ kind: 'list' })
  const focused = useRef<string | undefined>(undefined)

  useEffect(() => {
    if (!open || !focusId || focused.current === focusId) return
    const found = automations.data?.find((a) => a.id === focusId)
    if (found) {
      focused.current = focusId
      setScreen({ kind: 'edit', automation: found })
    }
  }, [open, focusId, automations.data])

  const close = () => {
    setScreen({ kind: 'list' })
    onClose()
  }

  const listError = manage.update.error ?? manage.remove.error ?? automations.error

  return (
    <Modal
      open={open}
      onClose={close}
      title={t.automations}
      closeLabel={t.close}
      maxWidthClass="max-w-4xl"
    >
      {screen.kind === 'edit' ? (
        <AutomationBuilder
          key={screen.automation?.id ?? 'new'}
          baseId={baseId}
          workspaceId={workspaceId}
          automation={screen.automation}
          tables={tables}
          onBack={() => setScreen({ kind: 'list' })}
          onSaved={(a) => setScreen({ kind: 'edit', automation: a })}
          onRuns={(a) => setScreen({ kind: 'runs', automation: a })}
        />
      ) : screen.kind === 'runs' ? (
        <RunHistory
          automation={screen.automation}
          workspaceId={workspaceId}
          onBack={() => setScreen({ kind: 'list' })}
          onEdit={() => setScreen({ kind: 'edit', automation: screen.automation })}
        />
      ) : (
        <>
          <div className="mb-3 flex items-start justify-between gap-3">
            <p className="text-sm text-[var(--db-text-muted)]">{t.automationsSubtitle}</p>
            <button
              type="button"
              className={buttonClass}
              onClick={() => setScreen({ kind: 'edit', automation: null })}
            >
              <Plus aria-hidden="true" className="h-3.5 w-3.5" />
              {t.automationNew}
            </button>
          </div>
          {listError ? (
            <p role="alert" className="mb-2 text-sm text-[var(--db-danger)]">
              {describeError(listError)}
            </p>
          ) : null}
          {automations.data && automations.data.length === 0 ? (
            <p className="text-sm text-[var(--db-text-muted)]">{t.automationNone}</p>
          ) : null}
          <ul className="divide-y divide-[var(--db-border-subtle)]">
            {(automations.data ?? []).map((a) => (
              <li key={a.id} className="flex items-start justify-between gap-3 py-2.5">
                <div className="min-w-0">
                  <p className="truncate text-sm font-medium">{a.name}</p>
                  <p className="truncate text-xs text-[var(--db-text-muted)]">
                    {triggerLabel(a.trigger.type, t)} ·{' '}
                    {fill(t.automationStepCount, { n: (a.actions ?? []).length })}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <label className="mr-1 inline-flex items-center gap-1 text-xs">
                    <input
                      type="checkbox"
                      checked={a.enabled}
                      disabled={manage.update.isPending}
                      aria-label={fill(t.automationEnabledOf, { name: a.name })}
                      onChange={(e) =>
                        manage.update.mutate({
                          automationId: a.id,
                          body: { enabled: e.target.checked },
                        })
                      }
                    />
                    {t.automationEnabled}
                  </label>
                  <button
                    type="button"
                    className={iconButton}
                    aria-label={fill(t.automationRunsOf, { name: a.name })}
                    title={fill(t.automationRunsOf, { name: a.name })}
                    onClick={() => setScreen({ kind: 'runs', automation: a })}
                  >
                    <History aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className={iconButton}
                    aria-label={fill(t.automationEdit, { name: a.name })}
                    title={fill(t.automationEdit, { name: a.name })}
                    onClick={() => setScreen({ kind: 'edit', automation: a })}
                  >
                    <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className={`${iconButton} hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)]`}
                    aria-label={fill(t.automationDelete, { name: a.name })}
                    title={fill(t.automationDelete, { name: a.name })}
                    disabled={manage.remove.isPending}
                    onClick={() => {
                      if (!window.confirm(fill(t.automationDeleteConfirm, { name: a.name }))) return
                      manage.remove.mutate(a.id, {
                        onSuccess: () => notify(t.automationDeleted, 'info'),
                      })
                    }}
                  >
                    <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </Modal>
  )
}
