import { getSelectOptions, isNumericFormula } from './format.ts'
import type { GridColumn, GridUser } from './types.ts'

function quoteCell(value: string, separator: string): string {
  return value.includes(separator) || /["\r\n]/.test(value)
    ? `"${value.replaceAll('"', '""')}"`
    : value
}

export function encodeTSV(rows: readonly (readonly string[])[]): string {
  return rows.map((row) => row.map((value) => quoteCell(value, '\t')).join('\t')).join('\r\n')
}

function parseDelimited(text: string, separator: string): string[][] {
  const rows: string[][] = []
  let row: string[] = []
  let cell = ''
  let quoted = false
  let cellStarted = false
  let lineEnded = false
  for (let i = 0; i < text.length; i += 1) {
    const char = text[i]
    if (char === undefined) break
    lineEnded = false
    if (quoted) {
      if (char !== '"') cell += char
      else if (text[i + 1] === '"') {
        cell += '"'
        i += 1
      } else quoted = false
    } else if (char === '"' && !cellStarted) {
      quoted = true
      cellStarted = true
    } else if (char === separator) {
      row.push(cell)
      cell = ''
      cellStarted = false
    } else if (char === '\r' || char === '\n') {
      if (char === '\r' && text[i + 1] === '\n') i += 1
      row.push(cell)
      rows.push(row)
      row = []
      cell = ''
      cellStarted = false
      lineEnded = true
    } else {
      cell += char
      cellStarted = true
    }
  }
  if (!lineEnded) rows.push([...row, cell])
  return rows
}

export function parseTSV(text: string): string[][] {
  return parseDelimited(text, '\t')
}

export function encodeClipboardHTML(rows: readonly (readonly string[])[]): string {
  const escapeHtml = (text: string) =>
    text
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replace(/\r\n|\r|\n/g, '<br>')
  return `<table><tbody>${rows
    .map((row) => `<tr>${row.map((cell) => `<td>${escapeHtml(cell)}</td>`).join('')}</tr>`)
    .join('')}</tbody></table>`
}

function inertHTML(html: string): HTMLElement {
  // DOMParser documents are inert: scripts do not run and resources are not loaded.
  return new DOMParser().parseFromString(html, 'text/html').body
}

function htmlText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? ''
  if (node instanceof Element) {
    if (node.matches('script, style')) return ''
    if (node.matches('br')) return '\n'
  }
  return Array.from(node.childNodes, htmlText).join('')
}

export function parseClipboardHTML(html: string): string[][] {
  const table = inertHTML(html).querySelector('table')
  return table ? Array.from(table.rows, (row) => Array.from(row.cells, htmlText)) : []
}

export function writeGridClipboard(clipboard: DataTransfer, rows: readonly (readonly string[])[]) {
  clipboard.setData('text/plain', encodeTSV(rows))
  clipboard.setData('text/html', encodeClipboardHTML(rows))
}

export function readGridClipboard(clipboard: DataTransfer): string[][] | null {
  const text = clipboard.getData('text/plain')
  if (text !== '') return parseTSV(text)
  const html = clipboard.getData('text/html')
  if (html !== '') {
    const rows = parseClipboardHTML(html)
    if (rows.length) return rows
  }
  return clipboard.types.includes('text/plain') ? [['']] : null
}

type Decimal = { coefficient: bigint; scale: number }

function readDecimal(text: string): Decimal | null {
  const match = /^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(text)
  if (!match) return null
  const digits = (match[2] ?? '') + (match[3] ?? '')
  const exponent = Number(match[4] ?? 0)
  if (digits.length === 0 || digits.length > 120 || Math.abs(exponent) > 120) return null
  return {
    coefficient: BigInt((match[1] === '-' ? '-' : '') + digits),
    scale: (match[3]?.length ?? 0) - exponent,
  }
}

function decimalCell(coefficient: bigint, scale: number): number | string {
  if (coefficient === 0n) return 0
  const negative = coefficient < 0n
  const digits = (negative ? -coefficient : coefficient).toString()
  let text: string
  if (scale <= 0) text = digits + '0'.repeat(-scale)
  else {
    const padded = digits.padStart(scale + 1, '0')
    const fraction = padded.slice(-scale).replace(/0+$/, '')
    text = padded.slice(0, -scale) + (fraction ? `.${fraction}` : '')
  }
  if (negative) text = `-${text}`
  const number = Number(text)
  return String(number) === text ? number : `\u0000${text}`
}

function numberText(value: unknown): string {
  const text = String(value)
  return text.charCodeAt(0) === 0 ? text.slice(1) : text
}

const DAY_MS = 86_400_000

function dateDay(value: unknown): number | null {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return null
  const ms = Date.parse(`${value}T00:00:00Z`)
  return Number.isFinite(ms) && new Date(ms).toISOString().slice(0, 10) === value
    ? ms / DAY_MS
    : null
}

/** Extends an arithmetic progression when every selected source value fits it. */
export function seriesValue(values: readonly unknown[], index: number, type: string): unknown {
  const repeat = () => values[((index % values.length) + values.length) % values.length]
  if (values.length < 2) return repeat()
  if (type === 'date') {
    const days = values.map(dateDay)
    const [first, second] = days
    if (first == null || second == null) return repeat()
    const step = second - first
    if (days.some((day, i) => day !== first + step * i)) return repeat()
    const date = new Date((first + step * index) * DAY_MS)
    const iso = Number.isFinite(date.valueOf()) ? date.toISOString() : ''
    return /^\d{4}-/.test(iso) ? iso.slice(0, 10) : repeat()
  }
  if (type === 'number') {
    const numbers = values.map((value) => readDecimal(numberText(value)))
    if (!numbers.every((number) => number !== null)) return repeat()
    const scale = numbers.reduce((max, number) => Math.max(max, number.scale), -Infinity)
    const coefficients = numbers.map(
      (number) => number.coefficient * 10n ** BigInt(scale - number.scale),
    )
    const [first, second] = coefficients
    if (first === undefined || second === undefined) return repeat()
    const step = second - first
    if (coefficients.some((coefficient, i) => coefficient !== first + step * BigInt(i)))
      return repeat()
    return decimalCell(first + step * BigInt(index), scale)
  }
  return repeat()
}

export function formatClipboardCell(
  value: unknown,
  column: GridColumn,
  users: readonly GridUser[] = [],
): string {
  if (value == null) return ''
  switch (column.type) {
    case 'attachment':
      return Array.isArray(value)
        ? value
            .flatMap((file) => (file && typeof file.name === 'string' ? [file.name] : []))
            .join(', ')
        : ''
    case 'number':
      return numberText(value)
    case 'formula':
      return isNumericFormula(column) ? numberText(value) : String(value)
    case 'singleSelect':
      return (
        getSelectOptions(column.options).find((option) => option.id === value)?.name ??
        String(value)
      )
    case 'multiSelect': {
      const options = getSelectOptions(column.options)
      return Array.isArray(value)
        ? value
            .map((id) =>
              quoteCell(options.find((option) => option.id === id)?.name ?? String(id), ','),
            )
            .join(',')
        : ''
    }
    case 'collaborator':
    case 'createdBy':
    case 'lastModifiedBy':
      return users.find((user) => user.id === value)?.name ?? String(value)
    case 'link':
      // Linked records show their labels; a record without one is named by id,
      // which is also what a paste back into a link cell accepts.
      return Array.isArray(value)
        ? value
            .filter((id): id is string => typeof id === 'string')
            .map((id) => column.linkLabels?.[id] ?? id)
            .join(', ')
        : ''
    case 'longText':
      if (column.options?.richText === true) {
        return htmlText(inertHTML(String(value).replace(/<\/(p|div|li)>/gi, '</$1><br>'))).trimEnd()
      }
      return String(value)
    default:
      return String(value)
  }
}

/** Parses a spreadsheet cell without coercing numeric data through a float. */
export function parseClipboardCell(
  text: string,
  column: GridColumn,
  users: readonly GridUser[] = [],
): unknown {
  if (text === '') return null
  const value = text.trim()
  const lookup = (option: string) => option.trim().toLowerCase()
  switch (column.type) {
    case 'number': {
      const decimal = readDecimal(value)
      if (decimal) return decimalCell(decimal.coefficient, decimal.scale)
      break
    }
    case 'checkbox':
      if (/^(true|1|yes)$/i.test(value)) return true
      if (/^(false|0|no)$/i.test(value)) return false
      break
    case 'rating':
      if (/^\d+$/.test(value) && Number.isSafeInteger(Number(value))) return Number(value)
      break
    case 'singleSelect':
    case 'multiSelect': {
      const options = getSelectOptions(column.options)
      const find = (label: string) =>
        options.find((opt) => opt.id === label || lookup(opt.name) === lookup(label))
      if (column.type === 'singleSelect') {
        const match = find(value)
        if (match) return match.id
      } else {
        const labels = parseDelimited(value, ',').flat()
        const ids = labels.map((label) => find(label)?.id)
        if (ids.every((id) => id !== undefined)) return [...new Set(ids)]
      }
      break
    }
    case 'collaborator': {
      const id = users.find(
        (user) => user.id === value || lookup(user.email ?? '') === lookup(value),
      )
      const names = users.filter((user) => lookup(user.name) === lookup(value))
      if (id) return id.id
      if (names.length === 1) return names[0]?.id
      break
    }
    case 'link': {
      // A link is written as record ids. Anything else is refused here rather
      // than by the server, and a duplicate is refused rather than merged,
      // exactly as the server refuses it.
      const ids = parseDelimited(value, ',')
        .flat()
        .map((id) => id.trim())
      if (ids.length === 0) return null
      if (
        ids.some(
          (id) => !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id),
        )
      )
        break
      if (new Set(ids).size !== ids.length) break
      return ids
    }
    case 'date':
    case 'dateTime':
    case 'email':
    case 'url':
    case 'phone':
      return value || null
    default:
      return text
  }
  throw new Error(column.name)
}
