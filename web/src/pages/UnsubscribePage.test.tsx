import { fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useUnsubscribe } from '../lib/api/notifications'
import { I18nProvider } from '../lib/i18n'
import { UnsubscribePage } from './UnsubscribePage'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: ReactNode }) => <a href="/">{children}</a>,
}))
vi.mock('../lib/api/notifications', () => ({ useUnsubscribe: vi.fn() }))

const mutate = vi.fn()

function state(over: Partial<ReturnType<typeof useUnsubscribe>>) {
  vi.mocked(useUnsubscribe).mockReturnValue({
    mutate,
    isPending: false,
    isSuccess: false,
    error: null,
    ...over,
  } as unknown as ReturnType<typeof useUnsubscribe>)
}

function renderPage() {
  render(
    <I18nProvider>
      <UnsubscribePage token="tok" />
    </I18nProvider>,
  )
}

describe('UnsubscribePage', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('changes nothing until a button is pressed', () => {
    state({})
    renderPage()
    expect(mutate).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Stop these emails' }))
    expect(mutate).toHaveBeenCalledWith({ token: 'tok', all: false })
    fireEvent.click(screen.getByRole('button', { name: 'Stop all notification emails' }))
    expect(mutate).toHaveBeenCalledWith({ token: 'tok', all: true })
  })

  it('confirms, or says the link is not valid', () => {
    state({ isSuccess: true })
    const { unmount } = render(
      <I18nProvider>
        <UnsubscribePage token="tok" />
      </I18nProvider>,
    )
    expect(screen.getByRole('status').textContent).toContain('no longer send email')
    unmount()
    state({ error: new Error('not found') })
    renderPage()
    expect(screen.getByRole('alert').textContent).toContain('not valid')
  })
})
