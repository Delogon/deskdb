import { describe, expect, it } from 'vitest'
import type { PageVariable } from '../../lib/api/pages'
import {
  builtinVariables,
  pickKey,
  readVariables,
  unpickedVariables,
  validatePageSearch,
  writeVariable,
} from './pageVariables'

const declared: PageVariable[] = [
  { name: 'status', type: 'select' },
  { name: 'q', type: 'text', default: 'open' },
  { name: 'n', type: 'number' },
  { name: 'done', type: 'checkbox' },
  { name: 'due', type: 'dateRange' },
  { name: 'day', type: 'date' },
]

describe('page variables in the address', () => {
  it('round-trips every kind of value', () => {
    let search = {}
    const set = {
      status: 'opt1',
      q: '42',
      n: 7,
      done: false,
      due: { from: '2026-01-01' },
      day: '2026-02-03',
    }
    for (const [name, value] of Object.entries(set)) {
      search = writeVariable(declared, search, name, value)
    }
    expect(readVariables(declared, validatePageSearch(search))).toEqual(set)
  })

  it('has defaults, and keeps a cleared default cleared', () => {
    expect(readVariables(declared, {})).toEqual({ q: 'open' })
    const cleared = writeVariable(declared, {}, 'q', undefined)
    expect(cleared).toEqual({ 'v.q': null })
    expect(readVariables(declared, cleared)).toEqual({})
    expect(writeVariable(declared, cleared, 'q', 'open')).toEqual({})
    expect(writeVariable(declared, { 'v.status': 'a' }, 'status', '')).toEqual({})
  })

  it('takes a value of the wrong type as unset, and ignores what is not declared', () => {
    expect(
      readVariables(declared, {
        'v.n': 'many',
        'v.done': 'yes',
        'v.day': 'tomorrow',
        'v.due': 'x',
        'v.status': { a: 1 },
        'v.other': 'x',
      }),
    ).toEqual({ q: 'open' })
    expect(writeVariable(declared, {}, 'me', 'someone')).toEqual({})
    expect(validatePageSearch({ 'v.q': 'a', record: 'r', 'v.': 1 })).toEqual({ 'v.q': 'a' })
  })

  it('tells what the address set from what the person picked', () => {
    const search = { 'v.status': 'a', 'v.n': 3 }
    const values = readVariables(declared, search)
    // q has its default, which is the page's and not the address's.
    expect(unpickedVariables('p', search, values, new Set())).toEqual(['status', 'n'])
    const picked = new Set([pickKey('p', 'status', 'a')])
    expect(unpickedVariables('p', search, values, picked)).toEqual(['n'])
    // Another value in the address, or another page: not what was picked.
    expect(unpickedVariables('p', search, { status: 'b' }, picked)).toEqual(['status'])
    expect(unpickedVariables('other', search, values, picked)).toEqual(['status', 'n'])
  })

  it('takes today from the workspace time zone', () => {
    const now = new Date('2026-03-01T23:30:00Z')
    expect(builtinVariables('u', 'Europe/Berlin', now)).toMatchObject({
      me: 'u',
      today: '2026-03-02',
    })
    expect(builtinVariables('u', 'Not/AZone', now).today).toBe('2026-03-01')
  })
})
