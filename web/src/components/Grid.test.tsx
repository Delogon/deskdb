import { Grid, type GridColumn, type GridRow } from '@deskdb/grid'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

describe('@deskdb/grid', () => {
  it('virtualizes 100,000 rows × 100 columns under the 2,000 DOM cell budget', () => {
    const columns: GridColumn[] = Array.from({ length: 100 }, (_, i) => ({
      id: `col-${i}`,
      name: `Column ${i + 1}`,
      type: 'text',
      width: 160,
    }))
    const rows: GridRow[] = Array.from({ length: 100_000 }, (_, i) => ({
      id: `row-${i}`,
      values: { 'col-0': `Record ${i}`, 'col-1': `Val ${i}` },
    }))

    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        totalCount={100_000}
        frozenColumnCount={12}
        initialRect={{ width: 1280, height: 720 }}
      />,
    )

    const grid = screen.getByRole('grid')
    expect(grid.getAttribute('aria-rowcount')).toBe('100001')
    expect(grid.getAttribute('aria-colcount')).toBe('101')

    const cells = container.querySelectorAll('td')
    expect(cells.length).toBeGreaterThan(20)
    expect(cells.length).toBeLessThan(2000)
  })

  it('renders cleanly with default virtualizer options (no initialRect)', () => {
    const columns: GridColumn[] = [{ id: 'name', name: 'Name', type: 'text', isPrimary: true }]
    const rows: GridRow[] = [{ id: 'r1', values: { name: 'Alpha' } }]
    expect(() => render(<Grid columns={columns} rows={rows} />)).not.toThrow()
    expect(screen.getByRole('grid')).toBeTruthy()
  })

  it('supports keyboard navigation, inline cell editing, commit, and cancel', () => {
    const columns: GridColumn[] = [
      { id: 'name', name: 'Name', type: 'text', isPrimary: true },
      { id: 'done', name: 'Done', type: 'checkbox' },
      { id: 'created', name: 'Created', type: 'createdTime', readOnly: true },
    ]
    const rows: GridRow[] = [
      { id: 'r1', values: { name: 'Alpha', done: false, created: '2026-01-01T00:00:00Z' } },
      { id: 'r2', values: { name: 'Beta', done: true, created: '2026-01-02T00:00:00Z' } },
    ]
    const onCommitCell = vi.fn()

    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        onCommitCell={onCommitCell}
        initialRect={{ width: 900, height: 400 }}
      />,
    )

    const cell00 = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    expect(cell00).not.toBeNull()
    if (!cell00) return

    // Enter starts editing, Enter commits new value.
    fireEvent.click(cell00)
    fireEvent.keyDown(cell00, { key: 'Enter' })
    const input = screen.getByLabelText('Edit cell value') as HTMLInputElement
    expect(input.value).toBe('Alpha')
    fireEvent.change(input, { target: { value: 'Alpha updated' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'name', 'Alpha updated')

    // Escape cancels without committing.
    onCommitCell.mockClear()
    fireEvent.click(cell00)
    fireEvent.keyDown(cell00, { key: 'F2' })
    const input2 = screen.getByLabelText('Edit cell value') as HTMLInputElement
    fireEvent.change(input2, { target: { value: 'Discarded' } })
    fireEvent.keyDown(input2, { key: 'Escape' })
    expect(onCommitCell).not.toHaveBeenCalled()

    // Typing a printable key replaces the cell content directly.
    fireEvent.keyDown(cell00, { key: 'Z' })
    const input3 = screen.getByLabelText('Edit cell value') as HTMLInputElement
    expect(input3.value).toBe('Z')
    fireEvent.keyDown(input3, { key: 'Enter' })
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'name', 'Z')

    // Checkbox cell toggles on Space.
    onCommitCell.mockClear()
    const cell01 = container.querySelector<HTMLElement>('[data-grid-cell="0:1"]')
    expect(cell01).not.toBeNull()
    if (!cell01) return
    fireEvent.click(cell01)
    fireEvent.keyDown(cell01, { key: ' ' })
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'done', true)

    // Read-only cell ignores edit trigger.
    onCommitCell.mockClear()
    const cell02 = container.querySelector<HTMLElement>('[data-grid-cell="0:2"]')
    expect(cell02).not.toBeNull()
    if (!cell02) return
    fireEvent.click(cell02)
    fireEvent.keyDown(cell02, { key: 'Enter' })
    expect(screen.queryByLabelText('Edit cell value')).toBeNull()
    expect(onCommitCell).not.toHaveBeenCalled()
  })

  it('resizes columns via pointer drag, double-click auto-fit, and keyboard, and renders full-width add row', () => {
    const columns: GridColumn[] = [
      { id: 'name', name: 'Name', type: 'text', isPrimary: true, width: 180 },
      { id: 'notes', name: 'Notes', type: 'longText', width: 220 },
    ]
    const rows: GridRow[] = [
      { id: 'r1', values: { name: 'A remarkably descriptive record name', notes: 'Short' } },
    ]
    const onColumnResize = vi.fn()
    const onAddRow = vi.fn()

    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        onColumnResize={onColumnResize}
        onAddRow={onAddRow}
        labels={{ addRow: 'Add record' }}
        addRowShortcut="Shift+Enter"
        initialRect={{ width: 900, height: 400 }}
      />,
    )

    const handle = container.querySelector<HTMLButtonElement>('[data-resize-handle="name"]')
    expect(handle).not.toBeNull()
    if (!handle) return

    // Pointer drag updates width live and persists on pointerup.
    fireEvent.pointerDown(handle, { button: 0, clientX: 200, pointerId: 1 })
    fireEvent.pointerMove(window, { clientX: 280 })
    const header = container.querySelector<HTMLElement>('[data-grid-header="name"]')
    expect(header?.style.width).toBe('260px')
    fireEvent.pointerUp(window, { clientX: 280 })
    expect(onColumnResize).toHaveBeenCalledWith('name', 260)

    // Keyboard arrow nudge resizes and persists.
    onColumnResize.mockClear()
    fireEvent.keyDown(handle, { key: 'ArrowRight' })
    expect(onColumnResize).toHaveBeenCalledWith('name', 276)

    // Double-click auto-fits to content width and persists.
    onColumnResize.mockClear()
    fireEvent.doubleClick(handle)
    expect(onColumnResize).toHaveBeenCalledTimes(1)
    const fittedWidth = onColumnResize.mock.calls[0]?.[1] as number
    expect(fittedWidth).toBeGreaterThanOrEqual(104)
    expect(fittedWidth).toBeLessThanOrEqual(480)

    // Full-width Add record row is present and clickable.
    const addRowButton = container.querySelector<HTMLButtonElement>('[data-grid-add-row="true"]')
    expect(addRowButton).not.toBeNull()
    if (addRowButton) fireEvent.click(addRowButton)
    expect(onAddRow).toHaveBeenCalledTimes(1)

    // Shift+Enter from a focused cell triggers onAddRow.
    const cell00 = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    if (cell00) {
      fireEvent.click(cell00)
      fireEvent.keyDown(cell00, { key: 'Enter', shiftKey: true })
    }
    expect(onAddRow).toHaveBeenCalledTimes(2)
  })
})
