import { useCallback, useRef } from 'react'
import type { GridRow } from './types.ts'

/** Toggling a row's checkbox; a shift click selects the span since the last click. */
export function useRowSelection(
  rows: readonly GridRow[],
  selectedRowIds: ReadonlySet<string> | undefined,
  onSelectionChange: ((ids: Set<string>) => void) | undefined,
) {
  const lastSelectedIndex = useRef<number | null>(null)

  const toggleRowSelection = useCallback(
    (rowIndex: number, shiftKey: boolean) => {
      if (!onSelectionChange) return
      const next = new Set(selectedRowIds ?? [])
      const row = rows[rowIndex]
      if (!row) return

      if (shiftKey && lastSelectedIndex.current !== null) {
        const start = Math.min(lastSelectedIndex.current, rowIndex)
        const end = Math.max(lastSelectedIndex.current, rowIndex)
        for (let i = start; i <= end; i += 1) {
          const item = rows[i]
          if (item) next.add(item.id)
        }
      } else if (next.has(row.id)) {
        next.delete(row.id)
      } else {
        next.add(row.id)
      }
      lastSelectedIndex.current = rowIndex
      onSelectionChange(next)
    },
    [onSelectionChange, selectedRowIds, rows],
  )

  return toggleRowSelection
}
