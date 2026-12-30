import { Grid, type GridColumn, type GridRow } from '@deskdb/grid'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

const columns: GridColumn[] = [
  { id: 'name', name: 'Name', type: 'text', isPrimary: true },
  { id: 'notes', name: 'Notes', type: 'text' },
]
const rows: GridRow[] = [
  { id: 'r1', values: { name: 'Alpha', notes: 'one' } },
  { id: 'r2', values: { name: 'Beta', notes: 'two' } },
  { id: 'r3', values: { name: 'Gamma', notes: 'three' } },
]

afterEach(cleanup)

const cell = (row: number, col: number) =>
  document.querySelector<HTMLElement>(`[data-grid-cell="${row}:${col}"]`) as HTMLElement

describe('grid accessibility', () => {
  it('as part of a page leaves Tab to the browser and keeps its buttons out of the order', () => {
    const onExpandRecord = vi.fn()
    render(
      <Grid
        tabLeaves
        columns={columns}
        rows={rows}
        onExpandRecord={onExpandRecord}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    cell(0, 0).focus()
    expect(fireEvent.keyDown(cell(0, 0), { key: 'Tab' })).toBe(true)
    expect(fireEvent.keyDown(cell(0, 0), { key: 'Tab', shiftKey: true })).toBe(true)
    const buttons = screen.getAllByRole('button')
    expect(buttons.length).toBeGreaterThan(3)
    expect(buttons.filter((button) => button.getAttribute('tabindex') !== '-1')).toEqual([])
    fireEvent.keyDown(cell(1, 0), { key: ' ' })
    expect(onExpandRecord).toHaveBeenCalledWith('r2')
  })

  it('follows the ARIA grid pattern: roles, counts, indexes and a single tab stop', () => {
    render(
      <Grid
        columns={columns}
        rows={rows}
        totalCount={10}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    const grid = screen.getByRole('grid')
    expect(grid.getAttribute('aria-rowcount')).toBe('11')
    expect(grid.getAttribute('aria-colcount')).toBe('3')
    expect(screen.getAllByRole('columnheader').length).toBeGreaterThan(1)
    const body = screen.getAllByRole('row')
    expect(body[0]?.getAttribute('aria-rowindex')).toBe('1')
    expect(body[1]?.getAttribute('aria-rowindex')).toBe('2')
    expect(cell(0, 0).getAttribute('aria-colindex')).toBe('2')
    expect(document.querySelectorAll('[data-grid-cell][tabindex="0"]').length).toBe(1)
  })

  it('announces a committed edit in a live region', () => {
    render(
      <Grid
        columns={columns}
        rows={rows}
        onCommitCell={() => {}}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    cell(0, 1).focus()
    fireEvent.keyDown(cell(0, 1), { key: 'F2' })
    const input = screen.getByLabelText('Edit cell value')
    fireEvent.change(input, { target: { value: 'changed' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(screen.getByRole('status').textContent).toContain('Notes, row 1, updated to changed')
  })

  it('opens the keyboard help with F1 and Ctrl+/', () => {
    const onShowKeyboardHelp = vi.fn()
    render(
      <Grid
        columns={columns}
        rows={rows}
        onShowKeyboardHelp={onShowKeyboardHelp}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    fireEvent.keyDown(cell(0, 0), { key: 'F1' })
    fireEvent.keyDown(cell(0, 0), { key: '/', ctrlKey: true })
    expect(onShowKeyboardHelp).toHaveBeenCalledTimes(2)
  })

  it('fills down from the keyboard without dragging the fill handle', () => {
    const onCommitCells = vi.fn()
    render(
      <Grid
        columns={columns}
        rows={rows}
        onCommitCells={onCommitCells}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    cell(0, 1).focus()
    fireEvent.keyDown(cell(0, 1), { key: 'ArrowDown', shiftKey: true })
    fireEvent.keyDown(cell(0, 1), { key: 'd', ctrlKey: true })
    expect(onCommitCells).toHaveBeenCalledTimes(1)
    expect(onCommitCells.mock.calls[0]?.[0]).toEqual([
      { rowId: 'r2', columnId: 'notes', value: 'one' },
    ])
  })

  it('moves a column with Alt+Shift+Arrow instead of dragging its header', () => {
    const onColumnReorder = vi.fn()
    render(
      <Grid
        columns={columns}
        rows={rows}
        onColumnReorder={onColumnReorder}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    fireEvent.keyDown(cell(0, 0), { key: 'ArrowRight', altKey: true, shiftKey: true })
    expect(onColumnReorder).toHaveBeenCalledWith(['notes', 'name'])
  })

  describe('column menu button in the header', () => {
    const menuButton = (name: string) =>
      screen.getByRole('button', { name: `Field options for ${name}` })

    it('moves the column with Alt+Shift+Arrow and advertises the same keys', () => {
      const onColumnReorder = vi.fn()
      render(
        <Grid
          columns={columns}
          rows={rows}
          onColumnReorder={onColumnReorder}
          onHeaderMenu={() => {}}
          initialRect={{ width: 800, height: 400 }}
        />,
      )
      expect(menuButton('Name').getAttribute('aria-keyshortcuts')).toBe(
        'Alt+Shift+ArrowLeft Alt+Shift+ArrowRight',
      )
      expect(
        fireEvent.keyDown(menuButton('Name'), { key: 'ArrowRight', altKey: true, shiftKey: true }),
      ).toBe(false)
      expect(onColumnReorder).toHaveBeenCalledWith(['notes', 'name'])
    })

    it('never lets Alt+Arrow through to the browser (Back and Forward), even when no move happens', () => {
      const onColumnReorder = vi.fn()
      render(
        <Grid
          columns={columns}
          rows={rows}
          onColumnReorder={onColumnReorder}
          onHeaderMenu={() => {}}
          initialRect={{ width: 800, height: 400 }}
        />,
      )
      // First column: Alt+Shift+Left has nowhere to go; plain Alt+Left is Back in the browser.
      expect(
        fireEvent.keyDown(menuButton('Name'), { key: 'ArrowLeft', altKey: true, shiftKey: true }),
      ).toBe(false)
      expect(fireEvent.keyDown(menuButton('Name'), { key: 'ArrowLeft', altKey: true })).toBe(false)
      expect(onColumnReorder).not.toHaveBeenCalled()
    })

    it('swallows Alt+Arrow while the reorder is unavailable (saving, locked view)', () => {
      render(
        <Grid
          columns={columns}
          rows={rows}
          onHeaderMenu={() => {}}
          initialRect={{ width: 800, height: 400 }}
        />,
      )
      expect(menuButton('Notes').getAttribute('aria-keyshortcuts')).toBeNull()
      expect(fireEvent.keyDown(menuButton('Notes'), { key: 'ArrowLeft', altKey: true })).toBe(false)
      expect(fireEvent.keyDown(menuButton('Notes'), { key: 'ArrowRight', altKey: true })).toBe(
        false,
      )
    })
  })
})
