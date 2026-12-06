import { describe, expect, it } from 'vitest'
import { isMasked, MASKED_PLACEHOLDER, showMasks } from './personalMask'

describe('personal masks', () => {
  it('recognises the answer of the server', () => {
    expect(isMasked({ masked: true })).toBe(true)
    expect(isMasked({ masked: false })).toBe(false)
    expect(isMasked('P-0123456789')).toBe(false)
    expect(isMasked(null)).toBe(false)
    expect(isMasked(['masked'])).toBe(false)
  })

  it('shows one placeholder of constant length', () => {
    const values = { a: { masked: true }, b: 'plain', c: { masked: true } }
    const shown = showMasks(values)
    expect(shown).toEqual({ a: MASKED_PLACEHOLDER, b: 'plain', c: MASKED_PLACEHOLDER })
    expect(values.a).toEqual({ masked: true })
  })

  it('returns the same object when nothing is masked', () => {
    const values = { a: 'x' }
    expect(showMasks(values)).toBe(values)
  })
})
