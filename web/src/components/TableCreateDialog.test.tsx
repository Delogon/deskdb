import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { TableCreateDialog } from './TableCreateDialog'

function setup() {
  const onCreate = vi.fn().mockResolvedValue(undefined)
  render(
    <I18nProvider>
      <TableCreateDialog open onClose={() => {}} onCreate={onCreate} />
    </I18nProvider>,
  )
  return onCreate
}

describe('TableCreateDialog', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
  })

  it('creates a standard table without a storage', async () => {
    const onCreate = setup()
    fireEvent.change(screen.getByLabelText('Table name'), { target: { value: 'Tasks' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(onCreate).toHaveBeenCalledWith('Tasks', undefined))
  })

  it('creates a time series with its time and series fields', async () => {
    const onCreate = setup()
    fireEvent.change(screen.getByLabelText('Table name'), { target: { value: 'Readings' } })
    fireEvent.click(screen.getByLabelText('Time series'))
    expect(screen.getByText(/keeps no history of each record/)).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Name of series field 1'), {
      target: { value: 'Device' },
    })
    fireEvent.change(screen.getByLabelText('Type of series field 1'), {
      target: { value: 'singleSelect' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() =>
      expect(onCreate).toHaveBeenCalledWith('Readings', {
        kind: 'time_series',
        timeFieldName: 'Time',
        seriesFields: [{ name: 'Device', type: 'singleSelect' }],
      }),
    )
  })

  // M7-D17
  it('offers the time series only for a name that reads like a log, and only as a line', () => {
    setup()
    fireEvent.change(screen.getByLabelText('Table name'), { target: { value: 'Tasks' } })
    expect(screen.queryByText(/can be a time series/)).toBeNull()
    fireEvent.change(screen.getByLabelText('Table name'), {
      target: { value: 'Messwerte Halle 2' },
    })
    expect(screen.getByText(/can be a time series/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Make it a time series' }))
    expect(screen.queryByText(/can be a time series/)).toBeNull()
    expect((screen.getByLabelText('Time series') as HTMLInputElement).checked).toBe(true)
  })
})
