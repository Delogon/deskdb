import { describe, expect, it } from 'vitest'
import {
  floatHoldsExactly,
  isKept,
  numberFromText,
  numberToText,
  parseJson,
  stringifyJson,
} from './exact'

const kept = (digits: string) => `\u0000${digits}`

describe('parseJson', () => {
  it('leaves numbers a float holds exactly as numbers', () => {
    expect(parseJson('{"a":1,"b":2.5,"c":0.1,"d":-3,"e":[10,20],"f":1.5e3}')).toEqual({
      a: 1,
      b: 2.5,
      c: 0.1,
      d: -3,
      e: [10, 20],
      f: 1500,
    })
  })

  it('keeps every digit of a number a float cannot hold', () => {
    const parsed = parseJson(
      '{"big":9007199254740993,"precise":12345678901234567890.1234567891}',
    ) as { big: unknown; precise: unknown }
    expect(parsed.big).toBe(kept('9007199254740993'))
    expect(parsed.precise).toBe(kept('12345678901234567890.1234567891'))
    expect(isKept(parsed.big)).toBe(true)
  })

  it('sees trailing zeros for what they are: another spelling of the same value', () => {
    expect(parseJson('{"price":2.50,"count":1.000}')).toEqual({ price: 2.5, count: 1 })
  })

  it('never touches anything inside a string', () => {
    const text =
      '{"t":"123","u":"He said \\"42\\" and \\\\ 7","v":"a\\"b","w":"😀","x":"-1.5e3","y":"9007199254740993"}'
    expect(parseJson(text)).toEqual({
      t: '123',
      u: 'He said "42" and \\ 7',
      v: 'a"b',
      w: '😀',
      x: '-1.5e3',
      y: '9007199254740993',
    })
  })

  it('finds numbers after strings that hide quotes and backslashes', () => {
    expect(parseJson('{"a":"x\\\\" ,"b":9007199254740993}')).toEqual({
      a: 'x\\',
      b: kept('9007199254740993'),
    })
  })

  it('keeps a number in nested arrays and objects', () => {
    expect(parseJson('[{"v":[1,[9007199254740993]]}]')).toEqual([
      { v: [1, [kept('9007199254740993')]] },
    ])
  })

  it('refuses what is not JSON', () => {
    expect(() => parseJson('')).toThrow(SyntaxError)
    expect(() => parseJson('{a:1}')).toThrow(SyntaxError)
  })
})

describe('stringifyJson', () => {
  it('sends a number kept as text as the number it is', () => {
    const body = { values: { f: kept('9007199254740993'), g: 7, h: '9007199254740993' } }
    expect(stringifyJson(body)).toBe(
      '{"values":{"f":9007199254740993,"g":7,"h":"9007199254740993"}}',
    )
  })

  it('gives back what was read, digit for digit', () => {
    const text =
      '{"a":9007199254740993,"b":0.1,"c":"9007199254740993","d":[1,2.5],"e":-12345678901234567890.125}'
    expect(stringifyJson(parseJson(text))).toBe(text)
  })
})

describe('floatHoldsExactly', () => {
  it('is asked with what JavaScript makes of a number', () => {
    expect(floatHoldsExactly('0.1', 0.1)).toBe(true)
    expect(floatHoldsExactly('1e21', 1e21)).toBe(true)
    expect(floatHoldsExactly('9007199254740993', Number('9007199254740993'))).toBe(false)
    expect(
      floatHoldsExactly(
        '12345678901234567890.1234567891',
        Number('12345678901234567890.1234567891'),
      ),
    ).toBe(false)
  })
})

describe('numberFromText', () => {
  it('gives a number when a float holds it and its text otherwise', () => {
    expect(numberFromText('42')).toBe(42)
    expect(numberFromText(' 7.5 ')).toBe(7.5)
    expect(numberFromText('0.10')).toBe(0.1)
    expect(numberFromText('9007199254740993')).toBe(kept('9007199254740993'))
    expect(numberFromText('-12345678901234567890.5')).toBe(kept('-12345678901234567890.5'))
  })

  it('refuses what is not a number', () => {
    for (const bad of ['', 'abc', '12px', '1 2', '0x10', '1,5', 'Infinity', 'NaN', '--1']) {
      expect(() => numberFromText(bad), bad).toThrow(TypeError)
    }
  })
})

describe('numberToText', () => {
  it('writes a number out in full, where JavaScript would use an exponent', () => {
    expect(numberToText(2.5)).toBe('2.5')
    expect(numberToText(-3)).toBe('-3')
    expect(numberToText(1e21)).toBe('1000000000000000000000')
    expect(numberToText(1e-7)).toBe('0.0000001')
  })

  it('shows a number kept as text with every digit', () => {
    expect(numberToText(kept('12345678901234567890.1234567891'))).toBe(
      '12345678901234567890.1234567891',
    )
  })
})
