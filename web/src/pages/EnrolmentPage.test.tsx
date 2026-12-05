import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { EnrolmentPage } from './EnrolmentPage'

const signOut = vi.fn()
vi.mock('../lib/api/queries', () => ({ useSignOut: () => ({ mutate: signOut }) }))
vi.mock('../components/EnrolSecondFactor', () => ({
  EnrolSecondFactor: ({ onDone }: { onDone: () => void }) => (
    <button type="button" onClick={onDone}>
      enrol
    </button>
  ),
}))

describe('EnrolmentPage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    signOut.mockReset()
  })

  it('asks an admin for a second factor and lets them leave or go on', () => {
    const done = vi.fn()
    render(
      <I18nProvider>
        <EnrolmentPage onDone={done} />
      </I18nProvider>,
    )
    expect(screen.getByRole('heading', { name: 'Set up a second factor' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'enrol' }))
    expect(done).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(signOut).toHaveBeenCalledTimes(1)
  })
})
