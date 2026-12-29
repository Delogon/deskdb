import { describe, expect, it } from 'vitest'
import type { Field } from './api/generated'
import { normalizeViewConfig, parseViewConfig, viewConfigFor } from './viewConfig'

const field = (id: string, type: string, extra: Partial<Field> = {}): Field =>
  ({
    id,
    name: id,
    type,
    description: '',
    isPrimary: false,
    required: false,
    unique: false,
    readOnly: false,
    sortable: true,
    ordinal: 0,
    options: null,
    tableId: 't1',
    virtual: false,
    filterOperators: ['eq'],
    ...extra,
  }) as Field

const fields = [
  field('status', 'singleSelect'),
  field('when', 'date'),
  field('file', 'attachment', { sortable: false }),
  field('n', 'number'),
]

describe('parseViewConfig', () => {
  it('reads nothing from what is not an object', () => {
    expect(parseViewConfig(null)).toEqual({})
    expect(parseViewConfig([1])).toEqual({})
    expect(parseViewConfig('x')).toEqual({})
  })

  it('leaves out parts of the wrong shape and keeps the rest', () => {
    const config = parseViewConfig({
      sorts: [{ fieldId: 'n', direction: 'asc' }, { direction: 'asc' }, 3],
      rowHeight: 'huge',
      search: 4,
      kanban: { stackFieldId: 9 },
      columns: { hidden: ['a', 2], frozen: 'x' },
      future: { kept: true },
    })
    expect(config.sorts).toEqual([{ fieldId: 'n', direction: 'asc' }])
    expect(config.rowHeight).toBeUndefined()
    expect(config.search).toBeUndefined()
    expect(config.kanban).toBeUndefined()
    expect(config.columns?.hidden).toEqual(['a'])
    expect(config.columns?.frozen).toBeUndefined()
    expect((config as Record<string, unknown>).future).toEqual({ kept: true })
  })
})

describe('normalizeViewConfig', () => {
  it('drops what a formula loses once it reads linked records', () => {
    const total = field('total', 'formula', {
      sortable: false,
      filterOperators: [],
      options: { resultType: 'number', derived: true },
    })
    const over = { fieldId: 'total', operator: 'gt', value: 10 }
    const config = viewConfigFor(
      {
        sorts: [
          { fieldId: 'total', direction: 'asc' },
          { fieldId: 'n', direction: 'asc' },
        ],
        groups: [{ fieldId: 'total', direction: 'asc' }],
        filter: { operator: 'and', args: [over, { fieldId: 'n', operator: 'eq', value: 1 }] },
        summaries: [{ fieldId: 'total', operator: 'sum' }],
        colorRules: [{ color: 'red', filter: over }],
      },
      [...fields, total],
    )
    expect(config.sorts).toEqual([{ fieldId: 'n', direction: 'asc' }])
    expect(config.groups).toEqual([])
    expect(config.filter?.args).toEqual([{ fieldId: 'n', operator: 'eq', value: 1 }])
    expect(config.summaries).toEqual([])
    expect(config.colorRules).toEqual([])
  })

  it('drops entries that name a field the table no longer has', () => {
    const config = viewConfigFor(
      {
        sorts: [
          { fieldId: 'n', direction: 'asc' },
          { fieldId: 'gone', direction: 'asc' },
          { fieldId: 'file', direction: 'asc' },
        ],
        groups: [{ fieldId: 'gone', direction: 'asc' }],
        filter: { operator: 'and', args: [{ operator: 'eq', fieldId: 'gone', value: 1 }] },
        summaries: [
          { fieldId: 'n', operator: 'sum' },
          { fieldId: 'status', operator: 'sum' },
        ],
        colorByFieldId: 'n',
      },
      fields,
    )
    expect(config.sorts).toEqual([{ fieldId: 'n', direction: 'asc' }])
    expect(config.groups).toEqual([])
    expect(config.filter).toBeUndefined()
    expect(config.summaries).toEqual([{ fieldId: 'n', operator: 'sum' }])
    expect(config.colorByFieldId).toBeUndefined()
  })

  it('keeps a kanban, gallery and calendar only as far as their fields fit', () => {
    const config = normalizeViewConfig(
      {
        kanban: { stackFieldId: 'status', coverFieldId: 'n' },
        gallery: { fit: 'cover', coverFieldId: 'file' },
        calendar: { startFieldId: 'when', endFieldId: 'n', layout: 'week' },
      },
      fields,
    )
    expect(config.kanban).toEqual({ stackFieldId: 'status', coverFieldId: undefined })
    expect(config.gallery?.coverFieldId).toBe('file')
    expect(config.calendar).toEqual({ startFieldId: 'when', endFieldId: undefined, layout: 'week' })
    expect(
      normalizeViewConfig(
        { kanban: { stackFieldId: 'n' }, calendar: { startFieldId: 'n', layout: 'month' } },
        fields,
      ),
    ).toMatchObject({ kanban: undefined, calendar: undefined })
  })

  it('is the same on a second pass', () => {
    const once = viewConfigFor(
      { sorts: [{ fieldId: 'n', direction: 'asc' }], kanban: { stackFieldId: 'status' } },
      fields,
    )
    expect(normalizeViewConfig(once, fields)).toEqual(once)
  })
})
