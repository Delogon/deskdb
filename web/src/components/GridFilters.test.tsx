import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Field, Filter } from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { GridFilters } from './GridFilters'

const fields = [
  { id: 'f-title', name: 'Title', type: 'text', filterOperators: ['contains', 'eq'] },
] as unknown as Field[]

function renderFilters(filter?: Filter) {
  const onChange = vi.fn<(filter: Filter | undefined) => void>()
  render(
    <I18nProvider>
      <GridFilters fields={fields} filter={filter} startBlank onChange={onChange} />
    </I18nProvider>,
  )
  return onChange
}

describe('GridFilters', () => {
  it('opens an empty filter with one blank row, focused, and saves nothing', () => {
    const onChange = renderFilters()
    const field = screen.getByLabelText('Field name')
    expect(document.activeElement).toBe(field)
    expect(screen.getByLabelText('Value')).toBeTruthy()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('does not save the row until it has a value', () => {
    const onChange = renderFilters()
    fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'x' } })
    expect(onChange).toHaveBeenLastCalledWith({
      operator: 'and',
      args: [{ fieldId: 'f-title', operator: 'contains', value: 'x' }],
    })
    fireEvent.change(screen.getByLabelText('Value'), { target: { value: '' } })
    expect(onChange).toHaveBeenLastCalledWith(undefined)
  })

  it('does not add a blank row to a filter that already has conditions', () => {
    renderFilters({ fieldId: 'f-title', operator: 'eq', value: 'a' })
    expect(screen.getAllByLabelText('Value')).toHaveLength(1)
  })
})
