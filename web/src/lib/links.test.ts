import { describe, expect, it } from 'vitest'
import type { Field } from './api/queries'
import {
  fieldColumn,
  getLinkIds,
  linkClaims,
  linkOptionsOf,
  mergeClaims,
  recordLabel,
} from './links'

const field = (overrides: Partial<Field>): Field => ({
  id: 'f1',
  tableId: 't1',
  name: 'Name',
  description: '',
  type: 'text',
  options: {},
  ordinal: 0,
  isPrimary: false,
  required: false,
  unique: false,
  readOnly: false,
  sortable: true,
  virtual: false,
  ...overrides,
})

describe('link helpers', () => {
  it('reads record ids from a link value and ignores anything else', () => {
    expect(getLinkIds(['a', 'b'])).toEqual(['a', 'b'])
    expect(getLinkIds(['a', 7, '', 'b'])).toEqual(['a', 'b'])
    expect(getLinkIds('a')).toEqual([])
    expect(getLinkIds(null)).toEqual([])
    expect(getLinkIds(undefined)).toEqual([])
  })

  it('names a record by its primary value, with one predictable placeholder for a blank one', () => {
    const primary = field({ id: 'p', isPrimary: true })
    expect(recordLabel({ values: { p: '  Ada ' } }, primary, 'Untitled record')).toBe('Ada')
    expect(recordLabel({ values: { p: '   ' } }, primary, 'Untitled record')).toBe(
      'Untitled record',
    )
    expect(recordLabel({ values: {} }, primary, 'Untitled record')).toBe('Untitled record')
    expect(recordLabel({ values: { p: null } }, primary, 'Untitled record')).toBe('Untitled record')
    expect(recordLabel({ values: { p: 'Ada' } }, undefined, 'Untitled record')).toBe(
      'Untitled record',
    )
    // Other primary types read as the grid shows them.
    const rich = field({ id: 'r', isPrimary: true, type: 'longText', options: { richText: true } })
    expect(
      recordLabel({ values: { r: '<p><b>Bold</b> title</p>' } }, rich, 'Untitled record'),
    ).toBe('Bold title')
    const amount = field({ id: 'n', isPrimary: true, type: 'number' })
    expect(recordLabel({ values: { n: 12.5 } }, amount, 'Untitled record')).toBe('12.5')
    expect(recordLabel({ values: { n: null } }, amount, 'Untitled record')).toBe('Untitled record')
  })

  it('reads the link options from the typed link or from the raw options', () => {
    const typed = field({
      type: 'link',
      options: { targetTableId: 't2' },
      link: {
        targetTableId: 't2',
        relation: 'oneToMany',
        deleteBehavior: 'blockDelete',
        selfLink: false,
      },
    })
    expect(linkOptionsOf(typed)).toEqual({
      targetTableId: 't2',
      relation: 'oneToMany',
      deleteBehavior: 'blockDelete',
      selfLink: false,
    })
    expect(
      linkOptionsOf(
        field({
          type: 'link',
          options: {
            targetTableId: 't2',
            relation: 'manyToMany',
            deleteBehavior: 'clearReference',
          },
        }),
      ),
    ).toEqual({
      targetTableId: 't2',
      relation: 'manyToMany',
      deleteBehavior: 'clearReference',
      selfLink: false,
    })
    // The server's defaults fill in what the options leave out.
    expect(linkOptionsOf(field({ type: 'link', options: { targetTableId: 't2' } }))).toEqual({
      targetTableId: 't2',
      relation: 'manyToMany',
      deleteBehavior: 'clearReference',
      selfLink: false,
    })
    expect(linkOptionsOf(field({ type: 'link', options: {} }))).toBeUndefined()
    expect(linkOptionsOf(field({ type: 'text' }))).toBeUndefined()
    expect(linkOptionsOf(undefined)).toBeUndefined()
  })

  it('collects who claims which record, and merges claims without repeating a record', () => {
    const claims = linkClaims(
      [
        { id: 'r1', values: { owners: ['p1', 'p2'] } },
        { id: 'r2', values: { owners: ['p1'] } },
        { id: 'r3', values: {} },
        { id: 'r4', values: { owners: 'not a list' } },
      ],
      'owners',
    )
    expect([...claims]).toEqual([
      ['p1', ['r1', 'r2']],
      ['p2', ['r1']],
    ])
    mergeClaims(
      claims,
      new Map([
        ['p1', ['r2', 'r5']],
        ['p3', ['r9']],
      ]),
    )
    expect([...claims]).toEqual([
      ['p1', ['r1', 'r2', 'r5']],
      ['p2', ['r1']],
      ['p3', ['r9']],
    ])
  })

  it('turns a field into a grid column without its defaults', () => {
    expect(fieldColumn(field({ options: { format: 'integer' } }))).toEqual({
      id: 'f1',
      name: 'Name',
      type: 'text',
      options: { format: 'integer' },
    })
    expect(
      fieldColumn(field({ options: null as unknown as Record<string, unknown> })).options,
    ).toBeUndefined()
  })
})
