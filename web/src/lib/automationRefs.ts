// The references an automation step may use, as the builder offers them. The
// server checks the same rules when the automation is saved
// (internal/automations/registry.go); this only lists what is valid.
import type { AutomationAction, AutomationTrigger } from './api/automations'
import type { Field } from './api/generated'
import { fill, type Messages } from './i18n'

export interface RefOption {
  path: string
  label: string
}

/** Triggers whose run reads a record that still exists: conditions apply. */
export function hasLiveRecord(trigger: AutomationTrigger): boolean {
  return (
    trigger.type === 'record.created' ||
    trigger.type === 'record.updated' ||
    trigger.type === 'form.submitted' ||
    (trigger.type === 'button.pressed' && Boolean(trigger.tableId)) ||
    (trigger.type === 'schedule' && Boolean(trigger.dueFieldId))
  )
}

/** The table a trigger's record belongs to, if it has one. */
export function triggerTable(
  trigger: AutomationTrigger,
  formTable?: (viewId: string) => string | undefined,
): string | undefined {
  switch (trigger.type) {
    case 'record.created':
    case 'record.updated':
    case 'record.deleted':
    case 'button.pressed':
      return trigger.tableId || undefined
    case 'schedule':
      return trigger.dueFieldId ? trigger.tableId : undefined
    case 'form.submitted':
      return trigger.tableId || (trigger.viewId ? formTable?.(trigger.viewId) : undefined)
    default:
      return undefined
  }
}

function recordRefs(
  prefix: string,
  owner: string,
  fields: readonly Field[] | undefined,
  t: Messages,
): RefOption[] {
  const out: RefOption[] = [
    { path: `${prefix}.id`, label: fill(t.automationRefRecordId, { owner }) },
  ]
  for (const f of fields ?? []) {
    out.push({ path: `${prefix}.values.${f.id}`, label: `${owner}: ${f.name}` })
  }
  return out
}

/**
 * The references the step at index may use: what the trigger offers, and
 * what the steps before it produced.
 */
export function referenceOptions(
  trigger: AutomationTrigger,
  actions: readonly AutomationAction[],
  index: number,
  fieldsOf: (tableId: string) => readonly Field[] | undefined,
  t: Messages,
  formTable?: (viewId: string) => string | undefined,
): RefOption[] {
  const out: RefOption[] = []
  const triggerLabel = t.automationRefTrigger
  const table = triggerTable(trigger, formTable)
  if (table) {
    out.push(...recordRefs('trigger.record', triggerLabel, fieldsOf(table), t))
  }
  if (trigger.type === 'record.updated' && table) {
    for (const f of fieldsOf(table) ?? []) {
      out.push({
        path: `trigger.previous.values.${f.id}`,
        label: fill(t.automationRefPrevious, { field: f.name }),
      })
    }
  }
  if (trigger.type === 'schedule') {
    out.push({ path: 'trigger.scheduledAt', label: t.automationRefScheduledAt })
  }
  if (trigger.type === 'webhook.received') {
    out.push({ path: 'trigger.body', label: t.automationRefBody })
  }
  if (trigger.type === 'button.pressed') {
    out.push({ path: 'trigger.pressedBy', label: t.automationRefPressedBy })
    out.push({ path: 'trigger.page', label: t.automationRefPage })
  }
  out.push({ path: 'trigger.firedAt', label: t.automationRefFiredAt })

  actions.slice(0, Math.max(0, index)).forEach((action, i) => {
    const owner = fill(t.automationStep, { n: i + 1 })
    switch (action.type) {
      case 'record.create':
      case 'record.update':
        if (action.tableId) {
          out.push(...recordRefs(`steps.${i}.record`, owner, fieldsOf(action.tableId), t))
        }
        break
      case 'record.delete':
        out.push({ path: `steps.${i}.recordId`, label: fill(t.automationRefRecordId, { owner }) })
        break
      case 'url.call':
        out.push({ path: `steps.${i}.status`, label: fill(t.automationRefStatus, { owner }) })
        out.push({ path: `steps.${i}.body`, label: fill(t.automationRefResponse, { owner }) })
        break
    }
  })
  return out
}

/** Inserts a reference into a template at the end, in double braces. */
export function insertRef(template: string, path: string): string {
  const spacer = template === '' || template.endsWith(' ') ? '' : ' '
  return `${template}${spacer}{{${path}}}`
}
