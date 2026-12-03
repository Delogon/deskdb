import { describe, expect, it } from 'vitest'
import {
  conditionMatches,
  type FormCondition,
  type FormSettings,
  formPlan,
  pruneFormSettings,
  visibleFormPlan,
} from './formConditions'

// A small table whose fields cover every way a condition can compare.
const title = { id: 'title', name: 'Title', type: 'text', required: true }
const notes = { id: 'notes', name: 'Notes', type: 'longText' }
const price = { id: 'price', name: 'Price', type: 'number' }
const urgent = { id: 'urgent', name: 'Urgent', type: 'checkbox' }
const status = {
  id: 'status',
  name: 'Status',
  type: 'singleSelect',
  options: { options: [{ id: 'aaaaaaaaaa', name: 'Bug' }] },
}
const files = { id: 'files', name: 'Files', type: 'attachment', readOnly: true }
const created = { id: 'created', name: 'Created', type: 'createdTime', readOnly: true }
const fields = [title, notes, price, urgent, status, files, created]

const settings = (fields: FormSettings['fields'], extra: Partial<FormSettings> = {}) =>
  ({ ...extra, fields }) as FormSettings

const ids = (plan: { field: { id: string } }[]) => plan.map((entry) => entry.field.id)

describe('form conditions', () => {
  it('orders the fields as the form saved them', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'status' },
        { fieldId: 'title', label: 'Summary' },
        { fieldId: 'notes' },
      ]),
    )
    expect(ids(plan)).toEqual(['status', 'title', 'notes'])
    expect(plan[1]?.setting.label).toBe('Summary')
  })

  it('leaves read-only fields out and keeps required ones in', () => {
    const plan = formPlan(fields, settings([{ fieldId: 'notes' }]))
    expect(ids(plan)).toEqual(['notes', 'title'])
    expect(plan[1]?.setting.required).toBe(true)
  })

  it('shows every input field when the form has no settings', () => {
    expect(ids(formPlan(fields))).toEqual(['title', 'notes', 'price', 'urgent', 'status', 'files'])
  })

  it('omits link fields while retaining attachments and computed field rules', () => {
    const link = { id: 'link', name: 'Related', type: 'link' }
    expect(ids(formPlan([...fields, link]))).toEqual([
      'title',
      'notes',
      'price',
      'urgent',
      'status',
      'files',
    ])
    expect(
      ids(formPlan([...fields, link], settings([{ fieldId: 'link' }, { fieldId: 'files' }]))),
    ).toEqual(['files', 'title'])
  })

  it('drops fields the table no longer has', () => {
    const plan = formPlan(fields, settings([{ fieldId: 'gone' }, { fieldId: 'notes' }]))
    expect(ids(plan)).toEqual(['notes', 'title'])
  })

  it('hides a field until its condition matches', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ]),
    )
    expect(ids(visibleFormPlan(plan, { title: 'Launch' }))).toEqual(['title', 'urgent'])
    expect(ids(visibleFormPlan(plan, { title: 'Launch', urgent: true }))).toEqual([
      'title',
      'urgent',
      'notes',
    ])
    expect(ids(visibleFormPlan(plan, { title: 'Launch', urgent: false }))).toEqual([
      'title',
      'urgent',
    ])
  })

  it('cascades: a hidden field cannot reveal another one', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
        {
          fieldId: 'price',
          conditions: [{ fieldId: 'notes', operator: 'isNotEmpty' }],
        },
      ]),
    )
    // The notes hold a value, but the respondent cannot see them.
    expect(ids(visibleFormPlan(plan, { notes: 'Details', price: '10' }))).toEqual([
      'title',
      'urgent',
    ])
    expect(ids(visibleFormPlan(plan, { urgent: true, notes: 'Details', price: 10 }))).toEqual([
      'title',
      'urgent',
      'notes',
      'price',
    ])
  })

  it('keeps a hidden field out even when its conditions hold', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          hidden: true,
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ]),
    )
    expect(ids(visibleFormPlan(plan, { urgent: true }))).toEqual(['title', 'urgent'])
  })

  it('ignores conditions it cannot decide', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        {
          fieldId: 'notes',
          conditions: [
            { fieldId: 'gone', operator: 'isEmpty' },
            { fieldId: 'files', operator: 'isEmpty' },
            { fieldId: 'notes', operator: 'isEmpty' },
            { fieldId: 'created', operator: 'isEmpty' },
          ],
        },
      ]),
    )
    expect(ids(visibleFormPlan(plan, {}))).toEqual(['title', 'notes'])
  })

  it('compares numbers numerically and text exactly', () => {
    expect(
      conditionMatches(price, { fieldId: 'price', operator: 'is', value: '10' }, '10.00'),
    ).toBe(true)
    expect(conditionMatches(price, { fieldId: 'price', operator: 'is', value: '10' }, 10)).toBe(
      true,
    )
    expect(conditionMatches(price, { fieldId: 'price', operator: 'isNot', value: '10' }, 11)).toBe(
      true,
    )
    expect(
      conditionMatches(title, { fieldId: 'title', operator: 'is', value: 'Launch' }, ' Launch '),
    ).toBe(true)
    expect(
      conditionMatches(urgent, { fieldId: 'urgent', operator: 'is', value: 'false' }, false),
    ).toBe(true)
    expect(conditionMatches(title, { fieldId: 'title', operator: 'isEmpty' }, '  ')).toBe(true)
    expect(conditionMatches(title, { fieldId: 'title', operator: 'isNotEmpty' }, 'x')).toBe(true)
  })

  it('breaks a hand-edited loop instead of hanging', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        { fieldId: 'notes', conditions: [{ fieldId: 'price', operator: 'isNotEmpty' }] },
        { fieldId: 'price', conditions: [{ fieldId: 'notes', operator: 'isNotEmpty' }] },
      ]),
    )
    // The same side of the loop loses its condition as on the server, so the
    // form still renders and the remaining condition decides.
    expect(ids(visibleFormPlan(plan, { title: 'Launch' }))).toEqual(['title', 'notes'])
  })

  it('keeps a field the table requires shown and unconditional, as the server does', () => {
    // Saved before the table made Title required, or edited by hand: the
    // server refuses such a form, but it must still render and submit.
    const plan = formPlan(
      fields,
      settings([
        {
          fieldId: 'title',
          hidden: true,
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
        { fieldId: 'urgent' },
      ]),
    )
    expect(plan[0]?.setting.hidden).toBe(false)
    expect(plan[0]?.setting.conditions).toEqual([])
    expect(ids(visibleFormPlan(plan, {}))).toEqual(['title', 'urgent'])
  })

  it('drops conditions the server cannot decide, so the preview matches it', () => {
    const plan = formPlan(
      fields,
      settings([
        { fieldId: 'title' },
        {
          fieldId: 'notes',
          conditions: [
            { fieldId: 'urgent', operator: 'is', value: 'yes' },
            { fieldId: 'status', operator: 'is', value: 'cccccccccc' },
            { fieldId: 'price', operator: 'is', value: 'free' },
            { fieldId: 'price', operator: 'is', value: '   ' },
            { fieldId: 'urgent', operator: 'soundsLike', value: 'x' } as unknown as FormCondition,
            { fieldId: 'urgent', operator: 'is', value: 'true' },
            { fieldId: 'urgent', operator: 'is', value: 'true' },
          ],
        },
        { fieldId: 'urgent' },
        { fieldId: 'status' },
        { fieldId: 'price' },
      ]),
    )
    expect(plan[1]?.setting.conditions).toEqual([
      { fieldId: 'urgent', operator: 'is', value: 'true' },
    ])
    // Only the decidable condition is left, so an unticked checkbox hides
    // the notes and a ticked one shows them.
    expect(ids(visibleFormPlan(plan, { urgent: false }))).not.toContain('notes')
    expect(ids(visibleFormPlan(plan, { urgent: true }))).toContain('notes')
  })

  it('prunes what the table can no longer render', () => {
    const saved = settings(
      [
        { fieldId: 'notes', conditions: [{ fieldId: 'gone', operator: 'isEmpty' }] },
        { fieldId: 'price', conditions: [{ fieldId: 'files', operator: 'isEmpty' }] },
        { fieldId: 'urgent', hidden: true },
        {
          fieldId: 'status',
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ],
      {
        cover: { imageUrl: ' https://example.org/a.png ', height: 'large' },
        theme: 'dark',
        accent: '#aabbcc',
      },
    )
    const pruned = pruneFormSettings(saved, fields)
    expect(pruned.cover).toEqual({ imageUrl: 'https://example.org/a.png', height: 'large' })
    expect(pruned.theme).toBe('dark')
    expect(pruned.accent).toBe('#aabbcc')
    expect(pruned.fields[0]?.conditions).toEqual([])
    expect(pruned.fields[1]?.conditions).toEqual([])
    // A condition on a hidden field cannot be decided, so it goes too.
    expect(pruned.fields[3]?.conditions).toEqual([])
  })

  it('keeps required fields always shown and clears invalid appearance', () => {
    const saved = settings(
      [
        { fieldId: 'notes', conditions: [{ fieldId: 'price', operator: 'isNotEmpty' }] },
        { fieldId: 'title', hidden: true },
      ],
      { cover: { imageUrl: '  ' }, accent: 'blue' },
    )
    const pruned = pruneFormSettings(saved, fields)
    const title = pruned.fields.find((entry) => entry.fieldId === 'title')
    expect(title?.hidden).toBe(false)
    expect(title?.required).toBe(true)
    expect(pruned.cover).toBeUndefined()
    expect(pruned.accent).toBeUndefined()
  })
})
