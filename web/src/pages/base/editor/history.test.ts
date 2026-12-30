import { describe, expect, it } from 'vitest'
import { type Draft, type HistoryAction, historyReducer, startHistory, TOGETHER } from './history'

const draft: Draft = { name: 'a', icon: '', document: { version: 1, blocks: [] } }
const name = (value: string, more: Partial<HistoryAction> = {}): HistoryAction =>
  ({ type: 'change', to: (now: Draft) => ({ ...now, name: value }), ...more }) as HistoryAction
const run = (...actions: HistoryAction[]) => actions.reduce(historyReducer, startHistory(draft))

describe('undo and redo', () => {
  it('goes back and forth', () => {
    const undo: HistoryAction = { type: 'undo' }
    const redo: HistoryAction = { type: 'redo' }
    expect(run(name('b'), name('c'), undo).present.name).toBe('b')
    expect(run(name('b'), name('c'), undo, undo).present).toEqual(draft)
    expect(run(name('b'), name('c'), undo, undo, undo, redo, redo).present.name).toBe('c')
    // A new change forgets what was undone.
    expect(run(name('b'), undo, name('d'), redo).present.name).toBe('d')
  })

  it('takes typing in one property as one step', () => {
    const typed = run(
      name('b', { key: 'name', at: 0 }),
      name('bc', { key: 'name', at: TOGETHER - 1 }),
      name('bcd', { key: 'name', at: 3 * TOGETHER }),
      name('x', { key: 'other', at: 3 * TOGETHER }),
    )
    expect(typed.past.map((step) => step.name)).toEqual(['a', 'bc', 'bcd'])
  })

  it('joins a change to the one before', () => {
    expect(run(name('b'), name('c', { join: true }), { type: 'undo' }).present.name).toBe('a')
  })
})
