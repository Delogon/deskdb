import type { GridColumn, GridRow } from '@deskdb/grid'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { FieldValue, isEmptyValue } from './FieldValue'

function show(column: GridColumn, value: unknown) {
  const row: GridRow = { id: 'r1', values: { [column.id]: value } }
  return render(
    <I18nProvider>
      <FieldValue column={column} row={row} />
    </I18nProvider>,
  )
}

describe('isEmptyValue', () => {
  it('leaves out blanks but keeps zero and false', () => {
    expect(isEmptyValue(null)).toBe(true)
    expect(isEmptyValue(undefined)).toBe(true)
    expect(isEmptyValue('  ')).toBe(true)
    expect(isEmptyValue([])).toBe(true)
    expect(isEmptyValue(0)).toBe(false)
    expect(isEmptyValue(false)).toBe(false)
    expect(isEmptyValue(['a'])).toBe(false)
  })
})

describe('FieldValue', () => {
  it('shows a rating as stars that cannot be clicked', () => {
    const { container } = show({ id: 'f', name: 'Rating', type: 'rating', options: { max: 5 } }, 3)
    expect(container.querySelectorAll('svg')).toHaveLength(5)
    expect(container.querySelector('[inert]')).toBeTruthy()
    expect(container.textContent).not.toBe('')
  })

  it('shows a checkbox without committing', () => {
    const { container } = show({ id: 'f', name: 'Done', type: 'checkbox' }, true)
    const box = container.querySelector('input[type=checkbox]') as HTMLInputElement
    expect(box.checked).toBe(true)
    expect(box.disabled).toBe(true)
    expect(container.querySelector('[inert]')).toBeTruthy()
  })

  it('separates the thousands of a number', () => {
    show({ id: 'f', name: 'Cost', type: 'number', options: {} }, 3750)
    expect(screen.getByText(/3[.,  ]?750/).textContent).toMatch(/3\D750/)
  })

  it('shows multi select values as separate chips', () => {
    show(
      {
        id: 'f',
        name: 'Tags',
        type: 'multiSelect',
        options: {
          options: [
            { id: 'w', name: 'Web', color: '#2563eb' },
            { id: 'b', name: 'Brand', color: '#16a34a' },
          ],
        },
      },
      ['w', 'b'],
    )
    expect(screen.getByText('Web')).toBeTruthy()
    expect(screen.getByText('Brand')).toBeTruthy()
    expect(screen.queryByText('Web,Brand')).toBeNull()
  })

  it('formats a created time instead of printing ISO text', () => {
    const { container } = show(
      { id: 'f', name: 'Created', type: 'createdTime' },
      '2026-12-08T21:48:56.520818Z',
    )
    expect(container.textContent).toMatch(/2026/)
    expect(container.textContent).not.toContain('T21:48')
  })
})
