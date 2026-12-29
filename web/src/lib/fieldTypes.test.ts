import { describe, expect, it } from 'vitest'
import {
  canColourBy,
  canStackKanban,
  hasGroupTotal,
  isDayOnly,
  isDerived,
  isNumeric,
  isTemporal,
  summaryOperatorsFor,
  toGridColumn,
  valueTypeOf,
} from './fieldTypes'

const formula = (resultType?: string) => ({ type: 'formula', options: { resultType } })

describe('fieldTypes', () => {
  it('gives a formula the type of its result', () => {
    expect(valueTypeOf(formula('boolean'))).toBe('checkbox')
    expect(valueTypeOf(formula('date and time'))).toBe('dateTime')
    expect(valueTypeOf(formula('text'))).toBe('text')
    expect(valueTypeOf(formula())).toBeUndefined()
    expect(valueTypeOf({ type: 'rating' })).toBe('rating')
  })

  it('asks the same questions of a formula as of the type it gives', () => {
    expect(isNumeric(formula('number'))).toBe(true)
    expect(isNumeric({ type: 'autoNumber' })).toBe(true)
    expect(isNumeric(formula('text'))).toBe(false)
    expect(isTemporal(formula('date'))).toBe(true)
    expect(isTemporal({ type: 'createdTime' })).toBe(true)
    expect(isDayOnly(formula('date'))).toBe(true)
    expect(isDayOnly(formula('date and time'))).toBe(false)
    expect(hasGroupTotal(formula('boolean'))).toBe(true)
    expect(hasGroupTotal({ type: 'rating' })).toBe(false)
  })

  it('lists the summaries a footer offers', () => {
    expect(summaryOperatorsFor({ type: 'number' })).toContain('sum')
    expect(summaryOperatorsFor(formula('date'))).toContain('earliest')
    expect(summaryOperatorsFor(formula('boolean'))).toContain('checked')
    expect(summaryOperatorsFor({ type: 'text' })).toEqual(['count', 'empty', 'filled', 'unique'])
  })

  it('offers no calculation over a value that comes from linked records', () => {
    const derived = { type: 'formula', options: { resultType: 'number', derived: true } }
    for (const field of [derived, { type: 'lookup' }, { type: 'rollup' }]) {
      expect(isDerived(field)).toBe(true)
      expect(isNumeric(field)).toBe(false)
      expect(hasGroupTotal(field)).toBe(false)
      expect(summaryOperatorsFor(field)).toEqual(['count'])
    }
    expect(isTemporal({ type: 'formula', options: { resultType: 'date', derived: true } })).toBe(
      false,
    )
    expect(isDerived(formula('number'))).toBe(false)
    // Its values still show as what they are.
    expect(valueTypeOf(derived)).toBe('number')
  })

  it('names the fields a board stacks by and rows are coloured by', () => {
    expect(canStackKanban({ type: 'collaborator' })).toBe(true)
    expect(canStackKanban({ type: 'multiSelect' })).toBe(false)
    expect(canColourBy({ type: 'multiSelect' })).toBe(true)
  })

  it('turns a field into a grid column, narrowing its options once', () => {
    expect(
      toGridColumn({ id: 'f1', name: 'Name', type: 'number', options: { format: 'integer' } }),
    ).toMatchObject({ id: 'f1', options: { format: 'integer' } })
    expect(toGridColumn({ id: 'f1', name: 'Name', type: 'text', options: null }).options).toBe(
      undefined,
    )
    expect(
      toGridColumn({ id: 'f1', name: 'Name', type: 'text', options: {} }, { readOnly: true }),
    ).toMatchObject({ readOnly: true })
  })
})
