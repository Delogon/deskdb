import type { Messages } from '../../lib/i18n'
import { buttonIcon, buttonPrimary } from '../ui/classes'

export const inputClass =
  'w-full min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
export const smallInput =
  'min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
export const buttonClass = buttonPrimary
export const quietButton =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
export const iconButton = buttonIcon

export function triggerLabel(type: string, t: Messages): string {
  switch (type) {
    case 'record.created':
      return t.automationTriggerRecordCreated
    case 'record.updated':
      return t.automationTriggerRecordUpdated
    case 'record.deleted':
      return t.automationTriggerRecordDeleted
    case 'form.submitted':
      return t.automationTriggerFormSubmitted
    case 'schedule':
      return t.automationTriggerSchedule
    case 'webhook.received':
      return t.automationTriggerWebhook
    case 'button.pressed':
      return t.automationTriggerButton
    default:
      return type
  }
}

export function actionLabel(type: string, t: Messages): string {
  switch (type) {
    case 'record.create':
      return t.automationActionRecordCreate
    case 'record.update':
      return t.automationActionRecordUpdate
    case 'record.delete':
      return t.automationActionRecordDelete
    case 'email.send':
      return t.automationActionEmail
    case 'user.notify':
      return t.automationActionNotify
    case 'url.call':
      return t.automationActionUrl
    default:
      return type
  }
}

export function runStatusLabel(status: string, t: Messages): string {
  switch (status) {
    case 'queued':
      return t.automationRunQueued
    case 'running':
      return t.automationRunRunning
    case 'succeeded':
      return t.automationRunSucceeded
    case 'failed':
      return t.automationRunFailed
    case 'skipped':
      return t.automationRunSkipped
    default:
      return status
  }
}
