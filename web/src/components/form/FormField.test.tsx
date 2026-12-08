import type { GridColumn } from '@deskdb/grid'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../lib/i18n'
import { FormField } from './FormField'

function setup(field: GridColumn, value = '') {
  const onChange = vi.fn()
  render(
    <I18nProvider>
      <FormField field={field} label="Field" required={false} value={value} onChange={onChange} />
    </I18nProvider>,
  )
  return onChange
}

describe('FormField rating', () => {
  const rating: GridColumn = { id: 'r', name: 'Score', type: 'rating', options: { max: 4 } }

  it('shows one button per step instead of a text box', () => {
    setup(rating)
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(screen.getAllByRole('button', { name: /^\d+ of 4$/ })).toHaveLength(4)
    expect(screen.getByRole('button', { name: '3 of 4' })).toBeTruthy()
  })

  it('sets the rating, and clears it by choosing it again or with the clear button', () => {
    const onChange = setup(rating, '2')
    fireEvent.click(screen.getByRole('button', { name: '3 of 4' }))
    expect(onChange).toHaveBeenLastCalledWith('3')
    fireEvent.click(screen.getByRole('button', { name: '2 of 4' }))
    expect(onChange).toHaveBeenLastCalledWith('')
    fireEvent.click(screen.getByRole('button', { name: 'Clear rating' }))
    expect(onChange).toHaveBeenLastCalledWith('')
  })
})

describe('FormField single select', () => {
  const select: GridColumn = {
    id: 's',
    name: 'Status',
    type: 'singleSelect',
    options: { options: [{ id: 'o1', name: 'Open', color: '' }] },
  }

  it('starts with a placeholder and can be cleared back to it', () => {
    const onChange = setup(select, 'o1')
    const box = screen.getByRole('combobox') as HTMLSelectElement
    const first = box.options[0]
    expect(first?.textContent).toBe('Choose an option')
    expect(first?.value).toBe('')
    fireEvent.change(box, { target: { value: '' } })
    expect(onChange).toHaveBeenCalledWith('')
  })
})
