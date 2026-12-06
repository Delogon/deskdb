import { describe, expect, it } from 'vitest'
import { formatCount } from './largeTable'

const about = (n: string) => `about ${n}`

describe('formatCount', () => {
  it('writes an exact count in full', () => {
    expect(formatCount(1234, 'exact', 'en', about)).toBe('1,234')
    expect(formatCount(1234, undefined, 'en', about)).toBe('1,234')
  })

  it('marks a capped count with a plus', () => {
    expect(formatCount(10_000, 'capped', 'en', about)).toBe('10,000+')
    expect(formatCount(10_000, 'capped', 'de', about)).toBe('10.000+')
  })

  it('rounds an estimate to two digits and says "about"', () => {
    expect(formatCount(2_134_567, 'estimate', 'en', about)).toBe('about 2.1 million')
    expect(formatCount(48_000, 'estimate', 'en', about)).toBe('about 48 thousand')
  })
})
