// Moving and resizing blocks on the grid. Blocks never overlap: whatever is in
// the way goes up into the room the moved block left, or down.
import type { PageBlock } from '../../../lib/api/pages'

export const COLUMNS = 12
export const MAX_HEIGHT = 40
export const MAX_ROW = 1000

export interface Rect {
  x: number
  y: number
  w: number
  h: number
}

const clamp = (value: number, low: number, high: number) =>
  Math.min(high, Math.max(low, Math.round(value)))

/** The nearest place on the grid. */
export function inGrid(rect: Rect): Rect {
  const w = clamp(rect.w, 1, COLUMNS)
  return {
    w,
    h: clamp(rect.h, 1, MAX_HEIGHT),
    x: clamp(rect.x, 0, COLUMNS - w),
    y: clamp(rect.y, 0, MAX_ROW),
  }
}

export const overlaps = (a: Rect, b: Rect) =>
  a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h

export const bottom = (blocks: readonly Rect[]) =>
  blocks.reduce((row, block) => Math.max(row, block.y + block.h), 0)

const sorted = <T extends Rect>(blocks: readonly T[]) =>
  [...blocks].sort((a, b) => a.y - b.y || a.x - b.x)

/** The blocks with one of them at a new place, and the others out of its way. */
export function place(blocks: readonly PageBlock[], id: string, to: Rect): PageBlock[] {
  const old = blocks.find((block) => block.id === id)
  if (!old) return [...blocks]
  const moved = { ...old, ...inGrid(to) }
  const settled: PageBlock[] = [moved]
  const others = sorted(blocks.filter((block) => block.id !== id))
  others.forEach((block, index) => {
    let next = block
    if (overlaps(next, moved) && moved.y > old.y) {
      // Moved down onto this one: it takes the room above, if it fits there.
      const up = { ...block, y: block.y - old.h }
      const free =
        up.y >= old.y &&
        ![...settled, ...others.slice(index + 1)].some((other) => overlaps(up, other))
      if (free) next = up
    }
    for (;;) {
      const hit = settled.find((other) => overlaps(next, other))
      if (!hit) break
      next = { ...next, y: hit.y + hit.h }
    }
    settled.push(next)
  })
  // A page is at most 1000 rows; a move that would push a block out is no move.
  if (settled.some((block) => block.y > MAX_ROW)) return [...blocks]
  const byId = new Map(settled.map((block) => [block.id, block]))
  return blocks.map((block) => byId.get(block.id) ?? block)
}

/**
 * One step with an arrow key. Up and down jump over a block in the way: the
 * two change places. Left and right push it down.
 */
export function step(
  blocks: readonly PageBlock[],
  id: string,
  dx: number,
  dy: number,
): PageBlock[] {
  const block = blocks.find((candidate) => candidate.id === id)
  if (!block) return [...blocks]
  const target = inGrid({ ...block, x: block.x + dx, y: block.y + dy })
  if (dy !== 0) {
    const hits = blocks.filter((other) => other.id !== id && overlaps(other, target))
    if (hits.length > 0) {
      const top = Math.min(...hits.map((hit) => hit.y))
      target.y = dy < 0 ? top : block.y + bottom(hits) - top
    }
  }
  return place(blocks, id, target)
}

/** One step of the size with Shift and an arrow key. */
export function grow(
  blocks: readonly PageBlock[],
  id: string,
  dw: number,
  dh: number,
): PageBlock[] {
  const block = blocks.find((candidate) => candidate.id === id)
  if (!block) return [...blocks]
  const w = Math.min(block.w + dw, COLUMNS - block.x)
  return place(blocks, id, { ...block, w, h: block.h + dh })
}

/** Where a new block goes: beside the last one when there is room, or below everything. */
export function freePlace(blocks: readonly Rect[], w: number, h: number): Rect {
  const last = sorted(blocks).at(-1)
  if (last) {
    const beside = { x: last.x + last.w, y: last.y, w, h }
    if (beside.x + w <= COLUMNS && !blocks.some((block) => overlaps(beside, block))) return beside
  }
  return { x: 0, y: bottom(blocks), w, h }
}

/** Puts a block right above another, which moves down with what is below it. */
export function insertAbove(
  blocks: readonly PageBlock[],
  id: string,
  block: Omit<PageBlock, 'y' | 'x'>,
): PageBlock[] {
  const below = blocks.find((candidate) => candidate.id === id)
  const at = { x: below?.x ?? 0, y: below?.y ?? bottom(blocks) }
  const added = { ...block, ...inGrid({ ...at, w: block.w, h: block.h }) }
  return place([...blocks, added], added.id, added)
}

/** The next id of the form b1, b2, that the page does not have. */
export function freeId(blocks: readonly { id: string }[]): string {
  const taken = new Set(blocks.map((block) => block.id))
  let number = 1
  while (taken.has(`b${number}`)) number++
  return `b${number}`
}

/** A copy of a block right below it. */
export function duplicate(blocks: readonly PageBlock[], id: string, copyId: string): PageBlock[] {
  const block = blocks.find((candidate) => candidate.id === id)
  if (!block) return [...blocks]
  const copy = { ...structuredClone(block), id: copyId, y: block.y + block.h }
  return place([...blocks, copy], copyId, copy)
}
