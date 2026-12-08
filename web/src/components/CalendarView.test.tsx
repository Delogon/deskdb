import type { GridColumn, GridRow } from '@deskdb/grid'
import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { calendarDays } from '../lib/calendar'
import { I18nProvider } from '../lib/i18n'
import { CalendarView } from './CalendarView'

const start: GridColumn = { id: 'due', name: 'Due', type: 'date' }
const rows: GridRow[] = [{ id: 'r1', values: { due: '2027-01-12', name: 'Launch' } }]
const primary: GridColumn = { id: 'name', name: 'Name', type: 'text', isPrimary: true }

function setNarrow(narrow: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: narrow,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as never
}

function mount(extra: Partial<React.ComponentProps<typeof CalendarView>> = {}) {
  const focus = new Date(2027, 0, 1)
  const onFocusChange = vi.fn()
  render(
    <I18nProvider>
      <CalendarView
        name="Plan"
        rows={rows}
        primary={primary}
        availableFields={[start]}
        startField={start}
        layout="month"
        focus={focus}
        days={calendarDays(focus, 'month', 1)}
        locked={false}
        onSettingsChange={() => {}}
        onFocusChange={onFocusChange}
        onOpen={() => {}}
        onMove={() => {}}
        onScroll={() => {}}
        loadingMore={false}
        onLoadMore={() => {}}
        {...extra}
      />
    </I18nProvider>,
  )
  return { onFocusChange }
}

afterEach(() => {
  setNarrow(false)
})

describe('CalendarView', () => {
  it('shows the seven-column month grid on a wide screen', () => {
    localStorage.setItem('deskdb_locale', 'en')
    setNarrow(false)
    mount()
    const days = document.querySelectorAll('[data-calendar-day]')
    expect(days.length).toBeGreaterThan(28)
    expect(document.querySelector('[data-calendar-layout="month"]')).not.toBeNull()
  })

  it('lists only the days with records on a phone instead of the grid', () => {
    localStorage.setItem('deskdb_locale', 'en')
    setNarrow(true)
    mount()
    const days = document.querySelectorAll('[data-calendar-day]')
    expect(days).toHaveLength(1)
    expect(days[0]?.getAttribute('data-calendar-layout')).toBe('month')
    expect(screen.getByText('Launch')).toBeTruthy()
    expect(document.querySelector('.grid-cols-7')).toBeNull()
  })

  it('says it moved to a month with records and goes back to today', () => {
    localStorage.setItem('deskdb_locale', 'en')
    const { onFocusChange } = mount({
      jump: { from: new Date(2026, 11, 1), to: new Date(2027, 0, 1) },
    })
    expect(screen.getByRole('status').textContent).toContain(
      'No records in December 2026; showing January 2027',
    )
    fireEvent.click(screen.getByRole('button', { name: 'Back to today' }))
    expect(onFocusChange).toHaveBeenCalledTimes(1)
  })

  it('shows no notice once another month is on show', () => {
    localStorage.setItem('deskdb_locale', 'en')
    mount({ jump: { from: new Date(2026, 11, 1), to: new Date(2027, 5, 1) } })
    expect(screen.queryByRole('button', { name: 'Back to today' })).toBeNull()
  })
})
