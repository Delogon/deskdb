import type {
  ActionType,
  Automation,
  AutomationAction,
  AutomationTrigger,
  AutomationValue,
} from '../../lib/api/automations'
import type { Filter } from '../../lib/api/generated'

export interface Draft {
  name: string
  enabled: boolean
  trigger: AutomationTrigger
  conditions?: Filter
  actions: AutomationAction[]
  /** Keys that keep each step's controls in place when steps move. */
  keys: string[]
  loopLimit: number
}

export function newKey() {
  return crypto.randomUUID()
}

export function draftOf(a: Automation | null, firstTable: string | undefined): Draft {
  if (!a) {
    return {
      name: '',
      enabled: false,
      trigger: { type: 'record.created', tableId: firstTable },
      actions: [],
      keys: [],
      loopLimit: 0,
    }
  }
  const actions = structuredClone(a.actions ?? [])
  return {
    name: a.name,
    enabled: a.enabled,
    trigger: structuredClone(a.trigger),
    conditions: a.conditions ? structuredClone(a.conditions) : undefined,
    actions,
    keys: actions.map(newKey),
    loopLimit: a.loopLimit,
  }
}

export function newAction(
  type: ActionType,
  firstTable: string | undefined,
  firstMember: string | undefined,
): AutomationAction {
  const to = firstMember ? [{ value: firstMember }] : []
  switch (type) {
    case 'record.create':
      return { type, tableId: firstTable, values: {} }
    case 'record.update':
      return { type, tableId: firstTable, recordId: { ref: 'trigger.record.id' }, values: {} }
    case 'record.delete':
      return { type, tableId: firstTable, recordId: { ref: 'trigger.record.id' } }
    case 'email.send':
      return { type, to, subject: { template: '' }, body: { template: '' } }
    case 'user.notify':
      return { type, to, subject: { template: '' }, body: { template: '' } }
    case 'url.call':
      return { type, method: 'POST', url: 'https://', headers: [], body: { template: '' } }
  }
}

/** A trigger as the server takes it: only the settings of its type. */
export function cleanTrigger(trigger: AutomationTrigger): AutomationTrigger {
  switch (trigger.type) {
    case 'record.created':
    case 'record.deleted':
      return { type: trigger.type, tableId: trigger.tableId }
    case 'record.updated':
      return { type: trigger.type, tableId: trigger.tableId, fieldIds: trigger.fieldIds ?? [] }
    case 'form.submitted':
      return { type: trigger.type, viewId: trigger.viewId }
    case 'schedule':
      return { type: trigger.type, schedule: trigger.schedule }
    case 'webhook.received':
      return { type: trigger.type, requireSignature: trigger.requireSignature ?? false }
    case 'button.pressed':
      return {
        type: trigger.type,
        tableId: trigger.tableId || undefined,
        pageId: trigger.pageId,
        blockId: trigger.blockId,
      }
  }
}

export function given(v: AutomationValue | undefined): boolean {
  return Boolean(v && (v.ref || v.template || (v.value !== undefined && v.value !== '')))
}

/** An action as the server takes it: empty optional values left out. */
export function cleanAction(action: AutomationAction): AutomationAction {
  const out = { ...action }
  if (out.body && !given(out.body)) delete out.body
  if (out.subject && !given(out.subject)) delete out.subject
  if (out.headers) out.headers = out.headers.filter((h) => h.name.trim() !== '')
  return out
}
