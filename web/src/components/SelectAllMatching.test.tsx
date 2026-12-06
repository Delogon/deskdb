import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { SelectAllMatching } from './SelectAllMatching'

function show(all: boolean, handlers: { onSelectAll?: () => void; onClear?: () => void } = {}) {
  return render(
    <I18nProvider>
      <SelectAllMatching
        loaded={200}
        totalText="about 2.1 million"
        all={all}
        onSelectAll={handlers.onSelectAll ?? (() => {})}
        onClear={handlers.onClear ?? (() => {})}
      />
    </I18nProvider>,
  )
}

describe('SelectAllMatching', () => {
  it('offers to select every matching record by filter', () => {
    const onSelectAll = vi.fn()
    show(false, { onSelectAll })
    expect(screen.getByText('All 200 loaded records are selected.')).toBeTruthy()
    fireEvent.click(
      screen.getByRole('button', { name: 'Select all about 2.1 million matching records' }),
    )
    expect(onSelectAll).toHaveBeenCalled()
  })

  it('says that all matching records are selected and offers to go back', () => {
    const onClear = vi.fn()
    show(true, { onClear })
    expect(screen.getByText('All about 2.1 million matching records are selected.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Select only the loaded records' }))
    expect(onClear).toHaveBeenCalled()
  })
})
