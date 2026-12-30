// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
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
