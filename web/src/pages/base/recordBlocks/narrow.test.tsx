// @vitest-environment jsdom
import { Grid } from '@deskdb/grid'
import { act, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useGridLabels } from '../../../lib/gridLabels'
import { I18nProvider, preloadLocale } from '../../../lib/i18n'
import { useTitleRoom } from './narrow'

function Probe({ width }: { width: number }) {
  const [ref, title] = useTitleRoom()
  return (
    <div
      ref={(element) => {
        if (element) Object.defineProperty(element, 'clientWidth', { value: width })
        ref(element)
      }}
    >
      {title ?? 'as saved'}
    </div>
  )
}

describe('the title column of a list block', () => {
  afterEach(() => vi.unstubAllGlobals())

  it.each([
    [343, '265'],
    [900, 'as saved'],
  ])('is %i wide: %s', (width, shown) => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    )
    act(() => {
      render(<Probe width={width} />)
    })
    expect(screen.getByText(shown)).toBeTruthy()
  })
})

function Footer() {
  const labels = useGridLabels()
  const columns = [{ id: 'a', name: 'A', type: 'text' }]
  return <Grid ariaLabel="Liste" columns={columns} rows={[]} labels={labels} />
}

describe('the footer of a grid in a block', () => {
  afterEach(() => localStorage.clear())

  it('counts the fields in German', async () => {
    localStorage.setItem('deskdb_locale', 'de')
    await preloadLocale()
    render(
      <I18nProvider>
        <Footer />
      </I18nProvider>,
    )
    expect(screen.getByText('1 Feld')).toBeTruthy()
  })
})
