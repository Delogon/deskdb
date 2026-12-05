import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider, useI18n } from './i18n'

// The German catalogue is a lazy chunk; a tab left open across a deploy cannot fetch it any more.
vi.mock('../locales', async (importOriginal) => {
  const original = await importOriginal<typeof import('../locales')>()
  return {
    ...original,
    loadMessages: vi.fn(async (locale: string) => {
      if (locale === 'de') throw new Error('Failed to fetch dynamically imported module')
      return original.loadMessages(locale as 'en')
    }),
  }
})

function Probe({ onResult }: { onResult?: (ok: boolean) => void }) {
  const { t, locale, setLocale } = useI18n()
  return (
    <div>
      <p data-testid="locale">{locale}</p>
      <p data-testid="save">{t.save}</p>
      <button type="button" onClick={() => setLocale('de').then((ok) => onResult?.(ok))}>
        switch
      </button>
    </div>
  )
}

beforeEach(() => {
  localStorage.clear()
  document.documentElement.lang = ''
})

describe('a language whose catalogue cannot be loaded', () => {
  it('keeps the previous language and does not store the choice when switching', async () => {
    const onResult = vi.fn()
    render(
      <I18nProvider>
        <Probe onResult={onResult} />
      </I18nProvider>,
    )
    await act(async () => {
      screen.getByText('switch').click()
    })
    await waitFor(() => expect(onResult).toHaveBeenCalledWith(false))
    expect(screen.getByTestId('locale').textContent).toBe('en')
    expect(screen.getByTestId('save').textContent).toBe('Save')
    expect(document.documentElement.lang).toBe('en')
    expect(localStorage.getItem('deskdb_locale')).toBeNull()
  })

  it('falls back to the default language as a whole when the stored one cannot load', async () => {
    localStorage.setItem('deskdb_locale', 'de')
    render(
      <I18nProvider>
        <Probe />
      </I18nProvider>,
    )
    await waitFor(() => expect(screen.getByTestId('locale').textContent).toBe('en'))
    expect(screen.getByTestId('save').textContent).toBe('Save')
    // <html lang> follows in a passive effect, which can run after the text above commits.
    await waitFor(() => expect(document.documentElement.lang).toBe('en'))
  })
})
