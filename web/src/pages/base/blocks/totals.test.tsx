// @vitest-environment jsdom
import { fireEvent, render, screen, within } from '@testing-library/react'
import axe from 'axe-core'
import { beforeEach, describe, expect, it } from 'vitest'
import type { BlockResult } from '../../../lib/api/pages'
import { I18nProvider } from '../../../lib/i18n'
import type { BlockProps } from './schema.gen'
import TotalsBlock, { type TotalsResult, type TotalsRow } from './totals'
import { formatAmount } from './totalsFormat'

const row = (
  name: string,
  total: number | string | null,
  more: Partial<TotalsRow> = {},
): TotalsRow => ({
  fieldId: name,
  name,
  options: { format: 'decimal', precision: 2 },
  total,
  missing: 0,
  ...more,
})

function show(result: Partial<TotalsResult>, props: Partial<BlockProps['totals']> = {}) {
  const block = { id: 'b1', type: 'totals', x: 0, y: 0, w: 12, h: 6, props: {} }
  const noop = () => {}
  return render(
    <I18nProvider>
      <TotalsBlock
        block={block}
        props={props as BlockProps['totals']}
        result={{ ok: true, recordId: 'r1', lines: 8, skipped: 0, ...result } as BlockResult}
        variables={{}}
        setVariable={noop}
        refresh={noop}
        canEdit={false}
      />
    </I18nProvider>,
  )
}

beforeEach(() => localStorage.setItem('deskdb_locale', 'en'))

const materials = {
  name: 'Materials',
  fields: [
    row('Steel', 9.48, { unit: 'kg', perUnit: 2.37, reference: 2.5, percent: 94.8, missing: 2 }),
    row('Price', 97.59, {
      options: { format: 'currency', precision: 2, currency: 'EUR' },
      perUnit: 24.3975,
    }),
  ],
}

describe('the totals block', () => {
  it('shows totals, amounts per unit, the share of a reference and what is missing', async () => {
    const { container } = show(
      { groups: [materials], skipped: 1, divideBy: { name: 'Pieces', value: 4 } },
      { label: 'Bill of materials', unitLabel: 'Per piece' },
    )
    const table = screen.getByRole('table', { name: 'Materials' })
    expect(within(table).getAllByRole('columnheader')).toHaveLength(4)
    const steel = within(table).getByRole('row', { name: /Steel/ })
    expect(within(steel).getByRole('rowheader').textContent).toBe('Steel2 of 7 lines have no value')
    expect(
      within(steel)
        .getAllByRole('cell')
        .map((cell) => cell.textContent),
    ).toEqual(['9.48\u00a0kg', '2.37\u00a0kg', '94.8% of 2.5\u00a0kg'])
    const price = within(table).getByRole('row', { name: /Price/ })
    expect(
      within(price)
        .getAllByRole('cell')
        .map((cell) => cell.textContent),
    ).toEqual(['€97.59', '€24.40', ''])
    expect(screen.getByText('Divided by Pieces: 4')).toBeTruthy()
    expect(screen.getByText(/1 of 8 lines is not counted/)).toBeTruthy()
    const found = await axe.run(container, { rules: { 'color-contrast': { enabled: false } } })
    expect(found.violations).toEqual([])
  })

  it('tells an unknown total from 0', () => {
    show({ groups: [{ fields: [row('Zinc', null, { missing: 8 }), row('Lead', 0)] }] })
    expect(screen.getByRole('row', { name: /Zinc/ }).textContent).toBe('ZincNo value')
    expect(screen.getByRole('row', { name: /Lead/ }).textContent).toBe('Lead0.00')
  })

  it('says when the divisor has no value', () => {
    show({ groups: [materials], divideBy: { name: 'Pieces', value: 0 } })
    expect(screen.getByText('No amounts per unit: Pieces has no value above 0.')).toBeTruthy()
  })

  it('folds every group but the first', () => {
    show({ groups: [materials, { fields: [row('Stock', 3)] }] })
    const other = screen.getByRole('button', { name: /Other fields/ })
    expect(other.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('Stock')).toBeNull()
    fireEvent.click(other)
    expect(screen.getByText('Stock')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /Materials/ }))
    expect(screen.queryByText('Steel')).toBeNull()
  })

  it('finds a field in any group of a long list', () => {
    const many = Array.from({ length: 20 }, (_, i) => row(`Property ${i}`, i))
    show({ groups: [materials, { name: 'Properties', fields: many }] })
    const search = screen.getByRole('searchbox', { name: 'Search the fields' })
    fireEvent.change(search, { target: { value: 'property 1' } })
    expect(screen.getAllByRole('rowheader')).toHaveLength(11)
    expect(screen.getByRole('status').textContent).toBe('11 fields')
    fireEvent.change(search, { target: { value: 'nothing' } })
    expect(screen.getByRole('status').textContent).toBe('No field matches.')
  })

  it('hides fields without a value, and shows them on request', () => {
    const fields = [
      row('Steel', 1),
      row('Zinc', null, { missing: 8 }),
      row('Lead', 0),
      row('Tin', 0, { missing: 1 }),
    ]
    const names = () => screen.getAllByRole('rowheader').map((cell) => cell.textContent)
    const { unmount } = show({ groups: [{ fields }] }, { hide: 'empty' })
    expect(names()).toEqual(['Steel', 'Lead', 'Tin1 of 8 lines has no value'])
    unmount()
    show({ groups: [{ fields }] }, { hide: 'zero' })
    expect(names()).toEqual(['Steel', 'Tin1 of 8 lines has no value'])
    fireEvent.click(screen.getByRole('button', { name: 'Show 2 hidden fields' }))
    expect(names()).toHaveLength(4)
  })

  it('says why there is nothing', () => {
    const { rerender } = show({ recordId: undefined })
    expect(screen.getByText('Choose a record to see its totals.')).toBeTruthy()
    rerender(<div />)
    show({ lines: 0, groups: [materials] })
    expect(screen.getByText('This record has no lines yet.')).toBeTruthy()
  })
})

describe('formatAmount', () => {
  const decimal = { format: 'decimal', precision: 2 }
  it.each([
    [1234.5, { format: 'integer' }, undefined, '1,235'],
    [12.345, { format: 'integer' }, undefined, '12.3'],
    [4, undefined, undefined, '4'],
    [0.001234, decimal, 'kg', '0.00123\u00a0kg'],
    [-9.4849, decimal, undefined, '-9.48'],
    [0, decimal, undefined, '0.00'],
    [0.237, { format: 'currency', precision: 2, currency: 'EUR' }, undefined, '€0.24'],
    [0.00123, { format: 'currency', precision: 2, currency: 'EUR' }, undefined, '€0.00123'],
    [12.5, { format: 'percent', precision: 1 }, undefined, '12.5%'],
  ])('writes %s', (value, options, unit, want) => {
    expect(formatAmount('en', value, options, unit)).toBe(want)
  })

  it('leaves a number that a person wrote as it is', () => {
    expect(formatAmount('en', 100, decimal, 'mg', true)).toBe('100\u00a0mg')
    expect(formatAmount('en', 0.125, { format: 'integer' }, undefined, true)).toBe('0.125')
  })
})

describe('numbers with more digits than a float holds', () => {
  // As lib/api/exact keeps them: the text, marked with a leading NUL.
  const kept = (text: string) => `\u0000${text}`

  it('shows every digit of a total, an amount per unit and the divisor', () => {
    show({
      groups: [
        {
          fields: [
            row('Atoms', kept('9007199254740993'), {
              options: { format: 'integer' },
              perUnit: kept('1234567890.12345678'),
              reference: kept('18014398509481986'),
              percent: kept('50.000000000000000001'),
            }),
          ],
        },
      ],
      divideBy: { name: 'Pieces', value: kept('7.0000000000000000001') },
    })
    const cells = within(screen.getByRole('row', { name: /Atoms/ }))
      .getAllByRole('cell')
      .map((cell) => cell.textContent)
    expect(cells[0]).toBe('9,007,199,254,740,993')
    expect(cells[1]).toBe('1,234,567,890')
    expect(cells[2]).toBe('50% of 18,014,398,509,481,986')
    expect(screen.queryByText(/NaN/)).toBeNull()
    expect(screen.getByText('Divided by Pieces: 7')).toBeTruthy()
  })
})
