// What a value is as a number, through lookups and rollups, and the text of a
// cell as a person reads it (formatClipboardCell is what a copy holds).
import { formatClipboardCell } from './clipboard.ts'
import { displayNumberText, formatNumberValue, isNumericFormula } from './format.ts'
import { formatExactNumber } from './numbers.ts'
import type { GridColumn, GridUser } from './types.ts'

/** The type and options a lookup or rollup cell is shown as. */
export function resolveDerived(column: Pick<GridColumn, 'type' | 'options'>): {
  type: string
  options?: Record<string, unknown>
} {
  let { type, options } = column
  while ((type === 'lookup' || type === 'rollup') && options) {
    if (type === 'rollup') {
      const mode = String(options.mode)
      type = ['all', 'any'].includes(mode)
        ? 'checkbox'
        : mode === 'concat'
          ? 'text'
          : 'computedNumber'
      return { type }
    }
    if (options.mode === 'count') return { type: 'number' }
    if (options.mode === 'join') return { type: 'text' }
    type = typeof options.targetType === 'string' ? options.targetType : ''
    options =
      options.targetOptions && typeof options.targetOptions === 'object'
        ? (options.targetOptions as Record<string, unknown>)
        : undefined
  }
  return {
    type: type === 'formula' && isNumericFormula({ options }) ? 'computedNumber' : type,
    options,
  }
}

/**
 * A number a formula or rollup computed, by the locale and with every digit.
 * Digits are grouped only from 10,000 up: nothing says whether such a number
 * is a year, and "2,026" is not one.
 */
export function formatComputedNumber(value: unknown): string {
  return formatExactNumber(displayNumberText(value), undefined, 'min2')
}

/** The number a field, formula, lookup or rollup shows, or null for any other value. */
export function formatNumericCell(value: unknown, column: GridColumn): string | null {
  if (value == null || Array.isArray(value)) return null
  const { type, options } = resolveDerived(column)
  if (type === 'number') return formatNumberValue(value, options)
  if (type === 'computedNumber') return formatComputedNumber(value) || null
  return null
}

/** A cell as text for reading: numbers by the locale, all else as it is copied. */
export function displayCellText(
  value: unknown,
  column: GridColumn,
  users?: readonly GridUser[],
): string {
  return formatNumericCell(value, column) ?? formatClipboardCell(value, column, users)
}
