import type { GridColumn, GridGroupHeader, GridRow } from './types.ts'

export const GUTTER_WIDTH = 76
export const HEADER_HEIGHT = 36
export const ADD_COLUMN_WIDTH = 44
export const ADD_ROW_HEIGHT = 38
export const MIN_COLUMN_WIDTH = 80
export const MAX_COLUMN_WIDTH = 800
export const AUTO_FIT_MIN_WIDTH = 104
export const AUTO_FIT_MAX_WIDTH = 480

export type RowItem = { rowIndex: number } | { group: GridGroupHeader }

export function colorWash(color: string | undefined): string | undefined {
  return color ? `color-mix(in srgb, ${color} 20%, var(--db-surface))` : undefined
}

export function clampWidth(width: number): number {
  return Math.max(MIN_COLUMN_WIDTH, Math.min(MAX_COLUMN_WIDTH, Math.round(width)))
}

export function measureTextWidth(text: string, font: string): number {
  if (
    typeof document !== 'undefined' &&
    typeof navigator !== 'undefined' &&
    !/jsdom/i.test(navigator.userAgent)
  ) {
    const canvas = document.createElement('canvas')
    const ctx = canvas.getContext('2d')
    if (ctx) {
      ctx.font = font
      return ctx.measureText(text).width
    }
  }
  return text.length * 7.8
}

export function formatValueForMeasure(value: unknown, col: GridColumn): string {
  if (value == null) return ''
  if (typeof value === 'boolean') return ''
  if (typeof value === 'string') {
    const clean = value.charCodeAt(0) === 0 ? value.slice(1) : value
    if (col.type === 'singleSelect') {
      const options = Array.isArray(col.options?.options)
        ? (col.options.options as { id?: string; name?: string }[])
        : []
      const match = options.find((o) => o.id === clean)
      return match?.name ?? clean
    }
    return clean
  }
  if (Array.isArray(value)) {
    return value.map((item) => String(item)).join(', ')
  }
  return String(value)
}

export function computeAutoFitWidth(col: GridColumn, rows: readonly GridRow[]): number {
  if (col.type === 'checkbox') return 104
  const headerWidth = measureTextWidth(col.name, '500 12px system-ui, sans-serif') + 52
  let widest = headerWidth
  const sampleLimit = Math.min(rows.length, 200)
  for (let i = 0; i < sampleLimit; i += 1) {
    const row = rows[i]
    if (!row) continue
    const text = formatValueForMeasure(row.values[col.id], col)
    if (!text) continue
    const measured = measureTextWidth(text, '400 13.5px system-ui, sans-serif') + 32
    if (measured > widest) widest = measured
  }
  return Math.max(AUTO_FIT_MIN_WIDTH, Math.min(AUTO_FIT_MAX_WIDTH, Math.ceil(widest)))
}

export interface GridLayout {
  items: RowItem[]
  itemByRow: number[]
}

/** Interleaves the group headers with the record rows; null when there are no groups. */
export function buildGridLayout(
  groupHeaders: readonly GridGroupHeader[] | undefined,
  rowCount: number,
): GridLayout | null {
  if (!groupHeaders?.length) return null
  const items: RowItem[] = []
  const itemByRow: number[] = []
  let groupIndex = 0
  for (let rowIndex = 0; rowIndex <= rowCount; rowIndex += 1) {
    let group = groupHeaders[groupIndex]
    while (group && group.beforeRow <= rowIndex) {
      items.push({ group })
      groupIndex += 1
      group = groupHeaders[groupIndex]
    }
    if (rowIndex < rowCount) {
      itemByRow.push(items.length)
      items.push({ rowIndex })
    }
  }
  return { items, itemByRow }
}
