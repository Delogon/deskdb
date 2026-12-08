import { describe, expect, it } from 'vitest'
import { fitView } from './NetworkCanvas'

describe('fitView', () => {
  it('zooms in on a small graph and centres it', () => {
    const view = fitView(
      [
        { x: 0, y: 0 },
        { x: 100, y: 50 },
      ],
      1000,
      600,
    )
    expect(view?.k).toBe(2)
    expect(view?.x).toBeCloseTo(-100)
    expect(view?.y).toBeCloseTo(-50)
  })

  it('zooms out so a wide graph fits with room for labels', () => {
    const view = fitView(
      [
        { x: -1000, y: 0 },
        { x: 1000, y: 100 },
      ],
      820,
      600,
    )
    // (820 - 180) / 2000
    expect(view?.k).toBeCloseTo(0.32)
  })

  it('has nothing to fit without positions', () => {
    expect(fitView([{}], 800, 600)).toBeUndefined()
  })
})
