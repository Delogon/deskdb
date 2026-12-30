import { describe, expect, it } from 'vitest'
import type { Field } from './api/generated'
import { hasLiveRecord, insertRef, referenceOptions, triggerTable } from './automationRefs'
import { fill, type Messages } from './i18n'

const t = {
  automationRefTrigger: 'Trigger',
  automationRefRecordId: '{owner}: record ID',
  automationRefPrevious: 'Trigger: previous {field}',
  automationRefScheduledAt: 'Trigger: scheduled time',
  automationRefBody: 'Trigger: request body',
  automationRefFiredAt: 'Trigger: time it fired',
  automationRefStatus: '{owner}: response status',
  automationRefResponse: '{owner}: response body',
  automationStep: 'Step {n}',
} as unknown as Messages

function field(id: string, name: string): Field {
  return { id, name } as Field
}

const fields: Record<string, Field[]> = {
  tasks: [field('f-title', 'Title'), field('f-stage', 'Stage')],
  log: [field('f-entry', 'Entry')],
}

describe('automation references', () => {
  it('offers the trigger record, previous values, and only earlier steps', () => {
    const refs = referenceOptions(
      { type: 'record.updated', tableId: 'tasks' },
      [
        { type: 'record.create', tableId: 'log' },
        { type: 'url.call', url: 'https://example.com/' },
        { type: 'record.delete', tableId: 'log' },
      ],
      2,
      (id) => fields[id],
      t,
    )
    const paths = refs.map((r) => r.path)
    expect(paths).toContain('trigger.record.id')
    expect(paths).toContain('trigger.record.values.f-title')
    expect(paths).toContain('trigger.previous.values.f-stage')
    expect(paths).toContain('steps.0.record.values.f-entry')
    expect(paths).toContain('steps.1.status')
    expect(paths).toContain('steps.1.body')
    // Step 3 itself and anything after it is not offered.
    expect(paths.some((p) => p.startsWith('steps.2'))).toBe(false)
    expect(refs.find((r) => r.path === 'trigger.record.values.f-title')?.label).toBe(
      'Trigger: Title',
    )
    expect(refs.find((r) => r.path === 'steps.0.record.id')?.label).toBe(
      fill('{owner}: record ID', { owner: 'Step 1' }),
    )
  })

  it('offers what schedules and webhooks carry', () => {
    const schedule = referenceOptions({ type: 'schedule' }, [], 0, () => undefined, t)
    expect(schedule.map((r) => r.path)).toEqual(['trigger.scheduledAt', 'trigger.firedAt'])
    const hook = referenceOptions({ type: 'webhook.received' }, [], 0, () => undefined, t)
    expect(hook.map((r) => r.path)).toEqual(['trigger.body', 'trigger.firedAt'])
  })

  it('knows which triggers have a live record and its table', () => {
    expect(hasLiveRecord({ type: 'record.created' })).toBe(true)
    expect(hasLiveRecord({ type: 'record.deleted' })).toBe(false)
    expect(hasLiveRecord({ type: 'webhook.received' })).toBe(false)
    expect(triggerTable({ type: 'form.submitted', viewId: 'v' }, () => 'tasks')).toBe('tasks')
    expect(triggerTable({ type: 'schedule' })).toBeUndefined()
  })

  it('offers the record of a button that has a table, and who pressed', () => {
    expect(hasLiveRecord({ type: 'button.pressed' })).toBe(false)
    expect(hasLiveRecord({ type: 'button.pressed', tableId: 'tasks' })).toBe(true)
    const plain = referenceOptions({ type: 'button.pressed' }, [], 0, () => undefined, t)
    expect(plain.map((r) => r.path)).toEqual([
      'trigger.pressedBy',
      'trigger.page',
      'trigger.firedAt',
    ])
  })

  it('inserts references in double braces', () => {
    expect(insertRef('', 'trigger.record.id')).toBe('{{trigger.record.id}}')
    expect(insertRef('Hello', 'a.b')).toBe('Hello {{a.b}}')
    expect(insertRef('Hello ', 'a.b')).toBe('Hello {{a.b}}')
  })
})
