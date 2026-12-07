import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { TimeSeriesHint } from './TimeSeriesHint'

vi.mock('./ConvertTableDialog', () => ({ ConvertTableDialog: () => null }))

function show(name: string, fieldTypes: string[], standard = true, empty = true) {
  return render(
    <I18nProvider>
      <TimeSeriesHint
        tableId="t1"
        name={name}
        fieldTypes={fieldTypes}
        standard={standard}
        empty={empty}
      />
    </I18nProvider>,
  )
}

describe('TimeSeriesHint', () => {
  it('needs a log name, a date-and-time field and a number field on an empty standard table', () => {
    const { unmount } = show('Readings', ['text', 'dateTime', 'number'])
    expect(screen.getByRole('button', { name: 'Make it a time series' })).toBeTruthy()
    unmount()
    for (const [name, types, standard, empty] of [
      ['Tasks', ['dateTime', 'number'], true, true],
      ['Readings', ['number'], true, true],
      ['Readings', ['dateTime'], true, true],
      ['Readings', ['dateTime', 'number'], false, true],
      ['Readings', ['dateTime', 'number'], true, false],
    ] as const) {
      const r = show(name, [...types], standard, empty)
      expect(screen.queryByText(/can be a time series/)).toBeNull()
      r.unmount()
    }
  })
})
