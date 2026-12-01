import {
  encodeClipboardHTML,
  encodeTSV,
  Grid,
  type GridColumn,
  parseClipboardCell,
  parseClipboardHTML,
  parseTSV,
} from '@datenbank/grid'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

describe('grid clipboard', () => {
  it('round-trips spreadsheet cells that contain tabs, quotes, and line breaks', () => {
    const values = [
      ['literal "<b>"', 'tabs\there'],
      ['first\nsecond', ''],
    ]
    expect(parseTSV(encodeTSV(values))).toEqual(values)
    expect(parseClipboardHTML(encodeClipboardHTML(values))).toEqual(values)
    expect(
      parseClipboardHTML('<table><tr><td>Safe<script>no</script><br>line</td></tr></table>'),
    ).toEqual([['Safe\nline']])
  })

  it('keeps decimal and integer precision when coercing pasted numbers', () => {
    const column = { id: 'value', name: 'Value', type: 'number' }
    expect(parseClipboardCell('9007199254740993', column)).toBe('\u00009007199254740993')
    expect(parseClipboardCell(' +00012.50 ', column)).toBe(12.5)
    expect(parseClipboardCell('0e25', column)).toBe(0)
    expect(parseClipboardCell('1e-8', column)).toBe('\u00000.00000001')
    expect(() => parseClipboardCell('unknown', column)).toThrow('Value')
  })

  it('copies a keyboard range as TSV and HTML, clears it in one cut, and pastes HTML at its top left', () => {
    const columns: GridColumn[] = [
      { id: 'name', name: 'Name', type: 'text' },
      { id: 'amount', name: 'Amount', type: 'number' },
    ]
    const rows = [
      { id: 'a', values: { name: 'Alpha', amount: '\u00009007199254740993' } },
      { id: 'b', values: { name: 'Beta', amount: 8 } },
    ]
    const onCommitCells = vi.fn()
    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        onCommitCells={onCommitCells}
        initialRect={{ width: 900, height: 400 }}
      />,
    )

    const first = container.querySelector('[data-grid-cell="0:0"]')
    const second = container.querySelector('[data-grid-cell="0:1"]')
    const last = container.querySelector('[data-grid-cell="1:1"]')
    if (!first || !second || !last) throw new Error('Expected cells')
    fireEvent.click(first)
    fireEvent.keyDown(first, { key: 'ArrowRight', shiftKey: true })
    fireEvent.keyDown(second, { key: 'ArrowDown', shiftKey: true })
    expect(container.querySelectorAll('[data-grid-range="true"]')).toHaveLength(4)

    const setData = vi.fn()
    fireEvent.copy(last, { clipboardData: { setData } })
    expect(setData).toHaveBeenCalledWith('text/plain', 'Alpha\t9007199254740993\r\nBeta\t8')
    expect(setData).toHaveBeenCalledWith(
      'text/html',
      expect.stringContaining('<td>9007199254740993</td>'),
    )
    fireEvent.cut(last, { clipboardData: { setData } })
    expect(onCommitCells).toHaveBeenLastCalledWith([
      { rowId: 'a', columnId: 'name', value: null },
      { rowId: 'a', columnId: 'amount', value: null },
      { rowId: 'b', columnId: 'name', value: null },
      { rowId: 'b', columnId: 'amount', value: null },
    ])

    fireEvent.paste(last, {
      clipboardData: {
        types: ['text/html'],
        getData: (type: string) =>
          type === 'text/html' ? '<table><tr><td>New</td><td>12</td></tr></table>' : '',
      },
    })
    expect(onCommitCells).toHaveBeenLastCalledWith([
      { rowId: 'a', columnId: 'name', value: 'New' },
      { rowId: 'a', columnId: 'amount', value: 12 },
    ])
  })

  it('pastes spreadsheet rows into an empty grid using Add record', () => {
    const onPasteNewRows = vi.fn()
    render(
      <Grid
        columns={[{ id: 'name', name: 'Name', type: 'text' }]}
        rows={[]}
        onAddRow={vi.fn()}
        onPasteNewRows={onPasteNewRows}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    fireEvent.paste(within(screen.getByRole('table')).getByRole('button', { name: 'Add record' }), {
      clipboardData: { types: ['text/plain'], getData: () => 'Alpha\nBeta' },
    })
    expect(onPasteNewRows).toHaveBeenCalledWith([{ name: 'Alpha' }, { name: 'Beta' }])
  })
})
