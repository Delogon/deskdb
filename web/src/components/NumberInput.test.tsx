// Numbers typed, pasted and shown in the person's locale (docs/NUMBERS.md).
import {
  displayCellText,
  encodeClipboardHTML,
  Grid,
  type GridColumn,
  inputNumberText,
  parseClipboardCell,
  pasteReadings,
} from '@deskdb/grid'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { FormView } from './FormView'
import { GridFilters } from './GridFilters'
import { DrawerField } from './RecordDrawer'

const amount: GridColumn = {
  id: 'n',
  name: 'Amount',
  type: 'number',
  options: { format: 'decimal', precision: 2 },
}
const percent: GridColumn = { ...amount, options: { format: 'percent' } }
const price: GridColumn = {
  ...amount,
  options: { format: 'currency', currency: 'EUR', precision: 2 },
}
const read = (text: string, column = amount, locale = 'de', plain = false) =>
  parseClipboardCell(text, column, [], { locale, plain })

describe('reading a number', () => {
  it.each([
    ['0,5', 0.5],
    ['-0,5', -0.5],
    ['−0,5', -0.5],
    [',5', 0.5],
    ['0.5', 0.5],
    ['1.5', 1.5],
    ['0.234', 0.234],
    ['1234.567', 1234.567],
    ['1.234', 1234],
    ['-1.234', -1234],
    ['1.234,5', 1234.5],
    ['1.234.567', 1234567],
    ['1234,5', 1234.5],
    ['1e3', 1000],
    ['9007199254740993,5', '\u00009007199254740993.5'],
    ['0,10000000000000000001', '\u00000.10000000000000000001'],
  ])('reads %s in German', (text, value) => {
    expect(read(text)).toBe(value)
  })

  it.each([
    ['0.5', 0.5],
    ['1.234', 1.234],
    ['1,234', 1234],
    ['1,234.5', 1234.5],
  ])('reads %s in English', (text, value) => {
    expect(read(text, amount, 'en')).toBe(value)
  })

  it('refuses what it would have to guess', () => {
    for (const text of ['1,234.5', '1,2,3', '12%', '5 €', 'x']) {
      expect(() => read(text)).toThrow('Amount')
    }
    for (const text of ['0,5', '1.234,5', '1,23']) {
      expect(() => read(text, amount, 'en')).toThrow('Amount')
    }
  })

  it('takes the sign of the field format, and no other', () => {
    expect(read('12,5 %', percent)).toBe(12.5)
    expect(read('-1.234,50 €', price)).toBe(-1234.5)
    expect(read('EUR 5', price)).toBe(5)
    expect(read('-€5.50', price, 'en')).toBe(-5.5)
    expect(() => read('5 $', price)).toThrow()
  })

  it('reads machine text as machine text', () => {
    expect(read('1.234', amount, 'de', true)).toBe(1.234)
    expect(read('0,5', amount, 'de', true)).toBe(0.5)
  })

  it('reads a pasted column of machine data as such throughout', () => {
    document.documentElement.lang = 'de'
    const plain = (...column: string[]) =>
      pasteReadings(
        column.map((cell) => [cell]),
        [amount],
        false,
      )[0]?.plain
    expect(plain('0.5', '1.125')).toBe(true)
    expect(plain('1.234', '2.500')).toBe(false)
    expect(plain('1.234', '0,5')).toBe(false)
    expect(plain('1.5', '1.234,5')).toBe(false)
    document.documentElement.lang = ''
  })

  it('shows computed numbers by the locale without losing digits', () => {
    document.documentElement.lang = 'de'
    const formula: GridColumn = {
      id: 'f',
      name: 'F',
      type: 'formula',
      options: { resultType: 'number' },
    }
    const sum: GridColumn = { id: 'r', name: 'R', type: 'rollup', options: { mode: 'sum' } }
    expect(displayCellText(2.5, formula)).toBe('2,5')
    expect(displayCellText('\u00001234567.00000000000000001', sum)).toBe(
      '1.234.567,00000000000000001',
    )
    expect(inputNumberText('1234.5')).toBe('1234,5')
    // A year stays a year: computed numbers are grouped from 10,000 up.
    expect(displayCellText(2026, formula)).toBe('2026')
    expect(displayCellText(9999, sum)).toBe('9999')
    expect(displayCellText(10000, formula)).toBe('10.000')
    document.documentElement.lang = ''
  })
})

describe('numbers in German', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'de')
    document.documentElement.lang = 'de'
  })
  afterEach(() => {
    localStorage.clear()
    document.documentElement.lang = ''
  })

  const paste = (cell: Element, text: string, html = '') =>
    fireEvent.paste(cell, {
      clipboardData: {
        types: html ? ['text/plain', 'text/html'] : ['text/plain'],
        getData: (type: string) => (type === 'text/plain' ? text : html),
      },
    })

  it('shows, types, edits and pastes them in the grid', () => {
    const onCommitCell = vi.fn()
    const onCommitCells = vi.fn()
    const columns: GridColumn[] = [
      amount,
      {
        id: 'f',
        name: 'Double',
        type: 'formula',
        readOnly: true,
        options: { resultType: 'number' },
      },
    ]
    const { container } = render(
      <Grid
        columns={columns}
        rows={[{ id: 'a', values: { n: 1.234, f: 2.5 } }]}
        onCommitCell={onCommitCell}
        onCommitCells={onCommitCells}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const cell = container.querySelector('[data-grid-cell="0:0"]') as HTMLElement
    expect(cell.textContent).toBe('1,23')
    const computed = container.querySelector('[data-grid-cell="0:1"]') as HTMLElement
    expect(computed.textContent).toBe('2,5')
    expect(computed.querySelector('span')?.className).toContain('text-right')

    fireEvent.doubleClick(cell)
    const input = screen.getByRole('textbox') as HTMLInputElement
    expect(input.value).toBe('1,234')
    fireEvent.change(input, { target: { value: '0,5' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onCommitCell).toHaveBeenLastCalledWith('a', 'n', 0.5)

    fireEvent.click(cell)
    paste(cell, '1.234')
    expect(onCommitCells).toHaveBeenLastCalledWith([{ rowId: 'a', columnId: 'n', value: 1234 }])

    // DeskDB's own copy is in machine form, so it comes back unchanged.
    const setData = vi.fn()
    fireEvent.copy(cell, { clipboardData: { setData } })
    expect(setData).toHaveBeenCalledWith('text/plain', '1.234')
    paste(cell, '1.234', setData.mock.calls.find(([type]) => type === 'text/html')?.[1])
    expect(onCommitCells).toHaveBeenLastCalledWith([{ rowId: 'a', columnId: 'n', value: 1.234 }])
  })

  it('pastes a copy made in another tab in machine form', () => {
    const onCommitCells = vi.fn()
    const html = encodeClipboardHTML([['7.125']])
    encodeClipboardHTML([['something else']])
    const { container } = render(
      <Grid
        columns={[amount]}
        rows={[{ id: 'a', values: {} }]}
        onCommitCells={onCommitCells}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const cell = container.querySelector('[data-grid-cell="0:0"]') as HTMLElement
    fireEvent.click(cell)
    paste(cell, '7.125', html)
    expect(onCommitCells).toHaveBeenLastCalledWith([{ rowId: 'a', columnId: 'n', value: 7.125 }])
  })

  it('edits and saves in the record drawer', async () => {
    const onSave = vi.fn(async () => {})
    render(
      <I18nProvider>
        <DrawerField field={amount} value={1.234} onSave={onSave} />
      </I18nProvider>,
    )
    const input = screen.getByRole('textbox') as HTMLInputElement
    expect(input.value).toBe('1,234')
    expect(input.className).toContain('text-right')
    fireEvent.change(input, { target: { value: '0,5' } })
    fireEvent.blur(input)
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(0.5))
    await waitFor(() => expect(input.disabled).toBe(false))
    fireEvent.change(input, { target: { value: '1,2,3' } })
    fireEvent.blur(input)
    expect(input.getAttribute('aria-invalid')).toBe('true')
    const message = document.getElementById(input.getAttribute('aria-describedby') ?? '')
    expect(message?.textContent).toBeTruthy()
  })

  it('submits a form with a decimal comma, and marks and focuses the first wrong field', async () => {
    const onCreate = vi.fn(async (_values: Record<string, unknown>) => 'r')
    render(
      <I18nProvider>
        <FormView
          name="Intake"
          fields={[
            { id: 't', name: 'Title', type: 'text' },
            { ...amount, defaultValue: 1.5 },
            {
              id: 'm',
              name: 'Tags',
              type: 'multiSelect',
              required: true,
              options: { options: [{ id: 'o', name: 'One' }] },
            },
          ]}
          locked={false}
          onConfigure={async () => {}}
          onCreate={onCreate}
          onUpload={async () => {}}
        />
      </I18nProvider>,
    )
    const input = (await screen.findByRole('textbox', { name: 'Amount' })) as HTMLInputElement
    expect(input.value).toBe('1,5')
    fireEvent.change(input, { target: { value: 'zwölf' } })
    const form = input.closest('form') as HTMLFormElement
    fireEvent.submit(form)
    await waitFor(() => expect(document.activeElement).toBe(input))
    expect(input.getAttribute('aria-invalid')).toBe('true')
    expect(input.className).toContain('border-[var(--db-danger)]')
    // The German texts load on their own.
    await waitFor(() =>
      expect(
        document.getElementById(input.getAttribute('aria-describedby') ?? '')?.textContent,
      ).toBe('Bitte geben Sie eine Zahl ein, zum Beispiel 1,5.'),
    )
    const tags = screen.getByRole('group', { name: /Tags/ })
    expect(tags.getAttribute('aria-invalid')).toBe('true')
    expect(document.getElementById(tags.getAttribute('aria-describedby') ?? '')?.textContent).toBe(
      'Bitte füllen Sie dieses Feld aus.',
    )
    expect(onCreate).not.toHaveBeenCalled()

    fireEvent.change(input, { target: { value: '0,5' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'One' }))
    fireEvent.submit(form)
    await waitFor(() => expect(onCreate).toHaveBeenCalledWith({ n: 0.5, m: ['o'] }))
    expect(input.getAttribute('aria-invalid')).toBe('false')
  })

  it('shows a saved filter number as typed and reads it back', () => {
    const onChange = vi.fn()
    render(
      <I18nProvider>
        <GridFilters
          fields={[{ id: 'n', name: 'Amount', type: 'number', filterOperators: ['eq'] } as never]}
          filter={{ fieldId: 'n', operator: 'eq', value: 1.234 }}
          onChange={onChange}
        />
      </I18nProvider>,
    )
    const input = screen.getByRole('textbox') as HTMLInputElement
    expect(input.value).toBe('1,234')
    fireEvent.change(input, { target: { value: '0,5' } })
    expect(onChange).toHaveBeenLastCalledWith({
      operator: 'and',
      args: [{ fieldId: 'n', operator: 'eq', value: 0.5 }],
    })
  })
})
