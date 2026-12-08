import type { GridColumn, GridRow } from '@deskdb/grid'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { KanbanView } from './KanbanView'

const status: GridColumn = {
  id: 'status',
  name: 'Status',
  type: 'singleSelect',
  options: {
    options: [
      { id: 'todo', name: 'To do', color: '#2563eb' },
      { id: 'done', name: 'Done', color: '#16a34a' },
    ],
  },
}
const fields: GridColumn[] = [
  { id: 'name', name: 'Name', type: 'text', isPrimary: true },
  status,
  { id: 'cost', name: 'Cost', type: 'number', options: {} },
  { id: 'note', name: 'Note', type: 'text' },
]

function mount(rows: GridRow[], onMove = vi.fn()) {
  render(
    <I18nProvider>
      <KanbanView
        name="Board"
        fields={fields}
        displayFields={fields}
        groupBy={status}
        rows={rows}
        counts={new Map()}
        locked={false}
        onGroupByChange={vi.fn()}
        onMove={onMove}
        onAdd={vi.fn()}
        onOpen={vi.fn()}
        onCoverChange={vi.fn()}
        onScroll={vi.fn()}
        loadingMore={false}
        onLoadMore={vi.fn()}
      />
    </I18nProvider>,
  )
  return onMove
}

const rows: GridRow[] = [{ id: 'r1', values: { name: 'Launch', status: 'todo', cost: 3750 } }]

describe('KanbanView', () => {
  it('has no select on the cards and offers a move menu', () => {
    const onMove = mount(rows)
    // Only the "stack by" select remains.
    expect(screen.getAllByRole('combobox')).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: /Move Launch/ }))
    expect(screen.queryByRole('menuitem', { name: 'To do' })).toBeNull()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Done' }))
    expect(onMove).toHaveBeenCalledWith('r1', 'done')
  })

  it('formats values and leaves out empty fields and the empty lane', () => {
    mount(rows)
    expect(screen.getByText(/3\D750/)).toBeTruthy()
    expect(screen.queryByText('Note')).toBeNull()
    expect(screen.queryByRole('region', { name: 'Uncategorized' })).toBeNull()
  })

  it('keeps the uncategorized lane when it holds records', () => {
    mount([{ id: 'r2', values: { name: 'Loose' } }])
    expect(screen.getByRole('region', { name: 'Uncategorized' })).toBeTruthy()
  })
})
