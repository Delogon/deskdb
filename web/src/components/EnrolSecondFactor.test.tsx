import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { EnrolSecondFactor } from './EnrolSecondFactor'

let report: (ready: boolean) => void = () => {}
vi.mock('./TwoFactorSection', () => ({
  TwoFactorSection: ({ onReady }: { onReady: (ready: boolean) => void }) => {
    report = onReady
    return <p>factors</p>
  },
}))

describe('EnrolSecondFactor', () => {
  beforeEach(() => localStorage.setItem('deskdb_locale', 'en'))

  it('moves on only once a factor exists and its recovery codes are saved', () => {
    const done = vi.fn()
    render(
      <I18nProvider>
        <EnrolSecondFactor onDone={done} continueLabel="Go on" waitingHint="Not yet" />
      </I18nProvider>,
    )
    const button = screen.getByRole('button', { name: 'Go on' }) as HTMLButtonElement
    expect(button.disabled).toBe(true)
    expect(screen.getByText('Not yet')).toBeTruthy()
    fireEvent.click(button)
    expect(done).not.toHaveBeenCalled()

    act(() => report(true))
    expect((screen.getByRole('button', { name: 'Go on' }) as HTMLButtonElement).disabled).toBe(
      false,
    )
    expect(screen.queryByText('Not yet')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Go on' }))
    expect(done).toHaveBeenCalledTimes(1)
  })
})
