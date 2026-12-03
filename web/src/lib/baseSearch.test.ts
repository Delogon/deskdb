import { describe, expect, it, vi } from 'vitest'
import type { SearchResult } from './api/generated'
import { describeHit, openHit } from './baseSearch'
import type { Messages } from './i18n'

const t = {
  kindTable: 'Table',
  kindField: 'Field',
  kindRecord: 'Record',
  trashKindView: 'View',
  viewGrid: 'Grid',
  viewList: 'List',
  searchPersonalView: 'Personal view',
  fieldTypeNumber: 'Number',
  fieldTypeSingleSelect: 'Single select',
  viewUntitled: 'Untitled record',
} as unknown as Messages

describe('describeHit', () => {
  it('names a table by itself', () => {
    const hit: SearchResult = {
      kind: 'table',
      id: 't2',
      name: 'Acme contacts',
      tableId: 't2',
      tableName: 'Acme contacts',
    }
    expect(describeHit(hit, t)).toEqual({ label: 'Acme contacts', group: 'Table' })
  })

  it('says of a view what it is, whether it is personal, and where it lives', () => {
    const shared: SearchResult = {
      kind: 'view',
      id: 'v1',
      name: 'Pipeline',
      tableId: 't1',
      tableName: 'Deals',
      detail: 'grid',
    }
    const personal: SearchResult = {
      ...shared,
      id: 'v2',
      name: 'Mine',
      detail: 'list',
      personal: true,
    }
    expect(describeHit(shared, t)).toEqual({ label: 'Pipeline', group: 'View · Grid · Deals' })
    expect(describeHit(personal, t)).toEqual({
      label: 'Mine',
      group: 'Personal view · List · Deals',
    })
  })

  it('names a field with its type and its table, and shows an unknown type as it is', () => {
    const number: SearchResult = {
      kind: 'field',
      id: 'f1',
      name: 'Amount',
      tableId: 't1',
      tableName: 'Deals',
      detail: 'number',
    }
    expect(describeHit(number, t)).toEqual({ label: 'Amount', group: 'Field · Number · Deals' })
    expect(describeHit({ ...number, detail: 'futureType' }, t)).toEqual({
      label: 'Amount',
      group: 'Field · futureType · Deals',
    })
  })

  it('falls back to a title for a record without a name', () => {
    const record: SearchResult = {
      kind: 'record',
      id: 'r1',
      name: '',
      tableId: 't1',
      tableName: 'Leads',
    }
    expect(describeHit(record, t)).toEqual({ label: 'Untitled record', group: 'Record · Leads' })
    expect(describeHit({ ...record, name: 'Acme' }, t).label).toBe('Acme')
  })
})

describe('openHit', () => {
  const navigate = vi.fn()
  const go = (hit: SearchResult) =>
    openHit(navigate as unknown as Parameters<typeof openHit>[0], 'b1', hit)

  it('opens a table and a field in the table', () => {
    go({ kind: 'table', id: 't1', name: 'Leads', tableId: 't1', tableName: 'Leads' })
    go({
      kind: 'field',
      id: 'f1',
      name: 'Amount',
      tableId: 't1',
      tableName: 'Leads',
      detail: 'number',
    })
    expect(navigate).toHaveBeenNthCalledWith(1, {
      to: '/bases/$baseId/tables/$tableId',
      params: { baseId: 'b1', tableId: 't1' },
    })
    expect(navigate).toHaveBeenNthCalledWith(2, {
      to: '/bases/$baseId/tables/$tableId',
      params: { baseId: 'b1', tableId: 't1' },
    })
  })

  it('opens a view in its own route, without what the page before had in its address', () => {
    go({
      kind: 'view',
      id: 'v1',
      name: 'Board',
      tableId: 't1',
      tableName: 'Leads',
      detail: 'kanban',
    })
    expect(navigate).toHaveBeenLastCalledWith({
      to: '/bases/$baseId/tables/$tableId/views/$viewId',
      params: { baseId: 'b1', tableId: 't1', viewId: 'v1' },
      search: {},
    })
  })

  it('opens a record in its table with the drawer on it', () => {
    go({ kind: 'record', id: 'r1', name: 'Acme', tableId: 't1', tableName: 'Leads' })
    expect(navigate).toHaveBeenLastCalledWith({
      to: '/bases/$baseId/tables/$tableId',
      params: { baseId: 'b1', tableId: 't1' },
      search: { record: 'r1' },
    })
  })
})
