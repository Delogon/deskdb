// The server sends a number with every digit it was given. JavaScript has one
// number type, a 64-bit float, which cannot hold more than about sixteen
// significant digits: 9007199254740993 would come back as 9007199254740992,
// and sending it back would store the wrong value without anyone noticing.
//
// So a number that a float cannot hold exactly travels through this app as its
// text, marked with a leading NUL so that it cannot be mistaken for a text
// field's value. The server never sends a NUL inside text, so the mark is
// unambiguous. Numbers that a float holds exactly, which is nearly all of
// them, stay numbers.

/** The mark in front of a number kept as text. */
const KEPT = '\u0000'

/** A JSON number as the grammar of RFC 8259 allows it. */
const NUMBER = /-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/y

/** A number kept as text, as JSON.stringify writes it. */
const KEPT_JSON = /"\\u0000(-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?)"/g

/** Reports whether a value is a number kept as text. */
export function isKept(value: unknown): value is string {
  return typeof value === 'string' && value.charCodeAt(0) === 0
}

/**
 * Describes a decimal number by its digits and where the decimal point
 * stands, so that two spellings of one value are told apart from two values:
 * 2.50, 2.5 and 25e-1 all describe the same number.
 */
function identity(text: string): string {
  const match = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(text)
  if (!match) {
    return `not a number: ${text}`
  }
  const sign = match[1] ?? ''
  const whole = match[2] ?? ''
  const fraction = match[3] ?? ''
  const exponent = match[4] ?? '0'
  let digits = whole + fraction
  // The value is 0.digits times ten to this power.
  let point = whole.length + Number(exponent)
  digits = digits.replace(/^0+/, (zeros) => {
    point -= zeros.length
    return ''
  })
  digits = digits.replace(/0+$/, '')
  if (digits === '') {
    return '0'
  }
  return `${sign === '-' ? '-' : ''}${digits}e${point}`
}

/** Reports whether a float holds the number exactly as it was written. */
export function floatHoldsExactly(written: string, value: number): boolean {
  return identity(written) === identity(String(value))
}

/** Parses JSON, keeping the digits of every number the page cannot hold. */
export function parseJson(text: string): unknown {
  return JSON.parse(keepNumbers(text), (_key, value: unknown) => {
    if (isKept(value)) {
      const written = value.slice(1)
      const number = Number(written)
      return floatHoldsExactly(written, number) ? number : value
    }
    return value
  })
}

/** Writes JSON, sending a number kept as text as the number it is. */
export function stringifyJson(value: unknown): string {
  return JSON.stringify(value).replace(KEPT_JSON, '$1')
}

/**
 * The value to send for a number someone typed. It is a number when a float
 * holds it exactly and its text otherwise, so nothing is rounded on the way.
 * Throws when the text is not a number.
 */
export function numberFromText(text: string): number | string {
  const written = text.trim()
  NUMBER.lastIndex = 0
  if (NUMBER.exec(written)?.[0] !== written) {
    throw new TypeError(`Not a number: ${text}`)
  }
  const number = Number(written)
  return floatHoldsExactly(written, number) ? number : KEPT + written
}

/** The number as text with every digit it has, for showing it. */
export function numberToText(value: number | string): string {
  if (typeof value === 'string') {
    return isKept(value) ? value.slice(1) : value
  }
  const text = String(value)
  if (!/e/i.test(text)) {
    return text
  }
  // JavaScript writes large and tiny numbers with an exponent. A whole
  // number is written out in full; a fraction gets as many places as it has.
  if (Number.isInteger(value)) {
    return BigInt(value).toString()
  }
  const places = Math.max(0, -Math.floor(Math.log10(Math.abs(value))) + 16)
  return value.toFixed(places).replace(/\.?0+$/, '')
}

/**
 * Rewrites every number of a JSON text into text that carries the mark.
 * Nothing inside a string is touched: the scanner follows strings by their
 * quotes and escapes, and outside strings a digit or a minus sign only ever
 * starts a number.
 */
function keepNumbers(text: string): string {
  const quote = 34
  const backslash = 92
  const minus = 45
  let out = ''
  let copied = 0
  let inString = false
  let i = 0
  while (i < text.length) {
    const code = text.charCodeAt(i)
    if (inString) {
      if (code === backslash) {
        i += 2
        continue
      }
      if (code === quote) {
        inString = false
      }
      i += 1
      continue
    }
    if (code === quote) {
      inString = true
      i += 1
      continue
    }
    if (code === minus || (code >= 48 && code <= 57)) {
      NUMBER.lastIndex = i
      const token = NUMBER.exec(text)?.[0]
      if (token === undefined) {
        throw new SyntaxError('Unexpected character in JSON text')
      }
      out += text.slice(copied, i) + JSON.stringify(KEPT + token)
      i += token.length
      copied = i
      continue
    }
    i += 1
  }
  return out + text.slice(copied)
}
