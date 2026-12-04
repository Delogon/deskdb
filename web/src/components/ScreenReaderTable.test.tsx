import { type GridColumn, type GridRow, ScreenReaderTable } from '@deskdb/grid'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

const columns: GridColumn[] = [
  { id: 'name', name: 'Name', type: 'text', isPrimary: true },
  { id: 'done', name: 'Done', type: 'checkbox' },
]

function rows(count: number): GridRow[] {
  return Array.from({ length: count }, (_, index) => ({
    id: `r${index + 1}`,
    values: { name: `Record ${index + 1}`, done: index % 2 === 0 },
  }))
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('ScreenReaderTable', () => {
  it('renders a real table with column headers, a row header and a caption', () => {
    render(<ScreenReaderTable columns={columns} rows={rows(3)} ariaLabel="Tasks" />)
    const table = screen.getByRole('table', { name: 'Tasks' })
    expect(
      within(table)
        .getAllByRole('columnheader')
        .map((h) => h.textContent),
    ).toEqual(['Name', 'Done'])
    expect(
      within(table)
        .getAllByRole('rowheader')
        .map((h) => h.textContent),
    ).toEqual(['Record 1', 'Record 2', 'Record 3'])
    expect(screen.getByText('Showing records 1 to 3 of 3')).toBeTruthy()
    expect(within(table).getAllByText('Checked').length).toBe(2)
  })

  it('is paged and not virtualised', () => {
    render(<ScreenReaderTable columns={columns} rows={rows(60)} screenReaderPageSize={25} />)
    expect(screen.getAllByRole('row').length).toBe(26)
    expect(screen.getByText('Page 1 of 3')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(screen.getByText('Page 2 of 3')).toBeTruthy()
    expect(screen.getByText('Record 26')).toBeTruthy()
    expect(screen.getByText('Showing records 26 to 50 of 60')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Previous page' }))
    expect(screen.getByText('Record 1')).toBeTruthy()
  })

  it('asks for more records at the end of the loaded ones', () => {
    const onLoadMore = vi.fn()
    render(
      <ScreenReaderTable
        columns={columns}
        rows={rows(25)}
        screenReaderPageSize={25}
        hasMore
        onLoadMore={onLoadMore}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(onLoadMore).toHaveBeenCalledTimes(1)
  })

  it('summarises changes from realtime in a live region', () => {
    vi.useFakeTimers()
    const { rerender } = render(<ScreenReaderTable columns={columns} rows={rows(3)} />)
    const status = screen.getByRole('status')
    expect(status.textContent).toBe('')
    const next = rows(4)
    next[0] = { id: 'r1', values: { name: 'Renamed', done: true } }
    next.splice(1, 1)
    rerender(<ScreenReaderTable columns={columns} rows={next} />)
    act(() => {
      vi.advanceTimersByTime(500)
    })
    expect(status.textContent).toBe('Records changed: 1 added, 1 updated, 1 removed')
  })

  it('opens the record from its row', () => {
    const onExpandRecord = vi.fn()
    render(<ScreenReaderTable columns={columns} rows={rows(2)} onExpandRecord={onExpandRecord} />)
    fireEvent.click(screen.getByRole('button', { name: 'Expand record 2' }))
    expect(onExpandRecord).toHaveBeenCalledWith('r2')
  })
})
