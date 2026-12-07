import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { ReferenceField } from './ReferenceField'

vi.mock('../lib/api/queries', () => ({
  useTable: () => ({ data: { fields: [{ id: 'p', isPrimary: true }] } }),
}))
vi.mock('./RecordFinder', () => ({
  RecordFinder: ({ onPick }: { onPick: (r: { id: string; label: string }) => void }) => (
    <button type="button" onClick={() => onPick({ id: 'r2', label: 'Pump 2' })}>
      pick
    </button>
  ),
}))

const onSave = vi.fn().mockResolvedValue(undefined)
const field = { id: 'f', name: 'Device', options: { tableId: 't9' }, linkLabels: { r1: 'Pump 1' } }

const show = (value: unknown) =>
  render(
    <I18nProvider>
      <ReferenceField field={field} value={value} onSave={onSave} />
    </I18nProvider>,
  )

describe('ReferenceField', () => {
  beforeEach(() => onSave.mockClear())

  it('shows the record by its label and saves the id of the one picked', () => {
    show('r1')
    expect(screen.getByText('Pump 1')).toBeTruthy()
    fireEvent.click(screen.getByText('pick'))
    expect(onSave).toHaveBeenCalledWith('r2')
  })

  it('clears the reference', () => {
    show('r1')
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    expect(onSave).toHaveBeenCalledWith(null)
  })

  it('says when nothing is chosen', () => {
    show(null)
    expect(screen.getByText('No record chosen')).toBeTruthy()
  })
})
