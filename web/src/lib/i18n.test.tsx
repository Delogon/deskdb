import { act, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { formatBytes } from '../components/SnapshotsModal'
import { loadMessages, localeLoaders, locales } from '../locales'
import { en } from '../locales/en'
import { weekStartsOn } from './calendar'
import { detectLocale, formatNumber, I18nProvider, plural, useI18n } from './i18n'

function Probe() {
  const { t, locale, setLocale } = useI18n()
  return (
    <div>
      <p data-testid="locale">{locale}</p>
      <p data-testid="save">{t.save}</p>
      <button type="button" onClick={() => setLocale('de')}>
        switch
      </button>
    </div>
  )
}

beforeEach(() => {
  localStorage.clear()
})

describe('catalogues', () => {
  it('has a German entry, and only those, for every English key', async () => {
    const de = await loadMessages('de')
    expect(Object.keys(de).sort()).toEqual(Object.keys(en).sort())
  })

  it('keeps the placeholders of every message', async () => {
    const de = await loadMessages('de')
    const names = (text: string) => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()
    for (const [key, english] of Object.entries(en)) {
      expect(names(de[key as keyof typeof de]), key).toEqual(names(english))
    }
  })

  it('registers a loader for every locale', () => {
    expect(locales).toEqual(Object.keys(localeLoaders))
    expect(locales).toContain('de')
  })
})

describe('locale choice', () => {
  it('starts in the stored language once its catalogue is loaded', async () => {
    localStorage.setItem('deskdb_locale', 'de')
    expect(detectLocale()).toBe('de')
    await loadMessages('de')
    render(
      <I18nProvider>
        <Probe />
      </I18nProvider>,
    )
    expect(screen.getByTestId('save').textContent).toBe('Speichern')
    expect(document.documentElement.lang).toBe('de')
  })

  it('loads a catalogue that is not in memory yet and then switches', async () => {
    localStorage.setItem('deskdb_locale', 'en')
    render(
      <I18nProvider>
        <Probe />
      </I18nProvider>,
    )
    expect(screen.getByTestId('save').textContent).toBe('Save')
    await act(async () => {
      screen.getByText('switch').click()
    })
    await waitFor(() => expect(screen.getByTestId('locale').textContent).toBe('de'))
    expect(screen.getByTestId('save').textContent).toBe('Speichern')
    expect(localStorage.getItem('deskdb_locale')).toBe('de')
  })
})

describe('German formatting', () => {
  it('writes numbers with a decimal comma and a dot for thousands', () => {
    expect(formatNumber('de', 1234567.5)).toBe('1.234.567,5')
    expect(formatNumber('en', 1234567.5)).toBe('1,234,567.5')
    expect(formatBytes(3 * 1024 * 1024, 'de')).toBe('3,0 MiB')
  })

  it('writes dates in the German order', () => {
    const date = new Date(2026, 2, 4, 15, 30)
    expect(new Intl.DateTimeFormat('de', { dateStyle: 'medium' }).format(date)).toBe('04.03.2026')
    expect(new Intl.DateTimeFormat('de', { month: 'long' }).format(date)).toBe('März')
  })

  it('picks plural forms by the locale rules', () => {
    const forms = { one: 'Feld', other: 'Felder' }
    expect(plural('de', 1, forms)).toBe('Feld')
    expect(plural('de', 2, forms)).toBe('Felder')
    expect(plural('de', 0, forms)).toBe('Felder')
    // A locale with more forms uses its own and falls back to "other".
    expect(plural('pl', 5, { one: 'a', few: 'b', other: 'c' })).toBe('c')
    expect(plural('pl', 3, { one: 'a', few: 'b', other: 'c' })).toBe('b')
  })

  it('starts the calendar week on Monday in German and Sunday in English', () => {
    expect(weekStartsOn('de')).toBe(1)
    expect(weekStartsOn('en-US')).toBe(0)
  })
})
