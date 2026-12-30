import { describe, expect, it } from 'vitest'
import type { PageBlock } from '../../../lib/api/pages'
import {
  COLUMNS,
  duplicate,
  freeId,
  freePlace,
  grow,
  insertAbove,
  MAX_HEIGHT,
  overlaps,
  place,
  step,
} from './grid'

const at = (id: string, x: number, y: number, w: number, h: number): PageBlock => ({
  id,
  type: 'text',
  x,
  y,
  w,
  h,
  props: {},
})
const where = (blocks: PageBlock[]) =>
  Object.fromEntries(blocks.map(({ id, x, y, w, h }) => [id, [x, y, w, h]]))
const stack = [at('a', 0, 0, 12, 2), at('b', 0, 2, 12, 3), at('c', 0, 5, 12, 1)]

describe('the grid of the editor', () => {
  it('moves by one step and pushes what is in the way down', () => {
    const beside = [at('a', 0, 0, 6, 2), at('b', 6, 0, 6, 2)]
    expect(where(step(beside, 'a', 1, 0))).toEqual({ a: [1, 0, 6, 2], b: [6, 2, 6, 2] })
    expect(step(beside, 'a', -1, 0)).toEqual(beside)
  })

  it('lets a block change places with the one above or below', () => {
    const down = step(stack, 'a', 0, 1)
    expect(where(down)).toEqual({ b: [0, 0, 12, 3], a: [0, 3, 12, 2], c: [0, 5, 12, 1] })
    expect(where(step(down, 'a', 0, -1))).toMatchObject({ a: [0, 0, 12, 2], b: [0, 2, 12, 3] })
  })

  it('resizes inside the limits', () => {
    expect(where(grow(stack, 'a', -1, 1))).toEqual({
      a: [0, 0, 11, 3],
      b: [0, 3, 12, 3],
      c: [0, 6, 12, 1],
    })
    expect(grow([at('a', 0, 0, 1, 1)], 'a', -1, -1)).toEqual([at('a', 0, 0, 1, 1)])
    expect(grow(stack, 'a', 1, 0)).toEqual(stack)
  })

  it('finds a place for a new block, an id, and a copy', () => {
    expect(freePlace([], 6, 2)).toEqual({ x: 0, y: 0, w: 6, h: 2 })
    expect(freePlace([at('a', 0, 0, 6, 4)], 6, 2)).toEqual({ x: 6, y: 0, w: 6, h: 2 })
    expect(freePlace([at('a', 0, 0, 7, 4)], 6, 2)).toEqual({ x: 0, y: 4, w: 6, h: 2 })
    expect(freeId([{ id: 'b1' }, { id: 'b3' }])).toBe('b2')
    expect(where(duplicate(stack, 'a', 'z'))).toMatchObject({ z: [0, 2, 12, 2], b: [0, 4, 12, 3] })
    expect(where(insertAbove(stack, 'b', at('f', 0, 0, 6, 1)))).toMatchObject({
      a: [0, 0, 12, 2],
      f: [0, 2, 6, 1],
      b: [0, 3, 12, 3],
    })
  })

  it('never leaves blocks on top of each other or outside, whatever is done', () => {
    let seed = 7
    const random = (below: number) => {
      seed = (seed * 1103515245 + 12345) % 2147483648
      return Math.floor((seed / 2147483648) * below)
    }
    let blocks: PageBlock[] = []
    for (let round = 0; round < 3000; round++) {
      const id = blocks[random(blocks.length)]?.id ?? ''
      const kind = random(6)
      if (kind === 0 && blocks.length < 15) {
        const next = freePlace(blocks, 1 + random(12), 1 + random(8))
        blocks = [...blocks, { ...at(freeId(blocks), 0, 0, 1, 1), ...next }]
      } else if (kind === 1) blocks = step(blocks, id, random(3) - 1, 0)
      else if (kind === 2) blocks = step(blocks, id, 0, random(3) - 1)
      else if (kind === 3) blocks = grow(blocks, id, random(3) - 1, random(3) - 1)
      else if (kind === 4 && blocks.length < 15) blocks = duplicate(blocks, id, freeId(blocks))
      else {
        const to = { x: random(14) - 1, y: random(40) - 1, w: random(14), h: random(12) }
        blocks = place(blocks, id, to)
      }
      for (const [index, block] of blocks.entries()) {
        expect(block.x).toBeGreaterThanOrEqual(0)
        expect(block.y).toBeGreaterThanOrEqual(0)
        expect(block.x + block.w).toBeLessThanOrEqual(COLUMNS)
        expect(block.h).toBeLessThanOrEqual(MAX_HEIGHT)
        expect(blocks.slice(index + 1).some((other) => overlaps(block, other))).toBe(false)
      }
    }
  })
})
