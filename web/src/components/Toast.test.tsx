import { act, fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { ToastProvider, useToast } from './Toast'

function Probe() {
  const { notify, clear } = useToast()
  return (
    <>
      <button type="button" onClick={() => notify('Saved')}>
        notify
      </button>
      <button type="button" onClick={clear}>
        clear
      </button>
    </>
  )
}

describe('Toast', () => {
  it('clears every toast on request', () => {
    localStorage.setItem('deskdb_locale', 'en')
    render(
      <I18nProvider>
        <ToastProvider>
          <Probe />
        </ToastProvider>
      </I18nProvider>,
    )
    fireEvent.click(screen.getByText('notify'))
    expect(screen.getByText('Saved')).toBeTruthy()
    act(() => {
      fireEvent.click(screen.getByText('clear'))
    })
    expect(screen.queryByText('Saved')).toBeNull()
  })
})
