import type { Virtualizer } from '@tanstack/react-virtual'
import { useCallback } from 'react'
import type { GridLayout } from './gridMetrics.ts'
import type { CellPosition } from './types.ts'
import type { useGridRange } from './useGridRange.ts'

interface FocusCellOptions {
  rowCount: number
  columnCount: number
  rowVirtualizer: Virtualizer<HTMLDivElement, HTMLElement>
  columnVirtualizer: Virtualizer<HTMLDivElement, HTMLElement>
  pinnedCount: number
  layout: GridLayout | null
  scrollRef: { readonly current: HTMLElement | null }
  /** True while a cell editor is open; it keeps its own focus. */
  editingRef: { readonly current: boolean }
  setFocused: (cell: CellPosition | null) => void
  setGridSelection: ReturnType<typeof useGridRange>['setSelection']
}

/** Moves the focus and the selection to a cell and scrolls it into view. */
export function useFocusCell({
  rowCount,
  columnCount,
  rowVirtualizer,
  columnVirtualizer,
  pinnedCount,
  layout,
  scrollRef,
  editingRef,
  setFocused,
  setGridSelection,
}: FocusCellOptions) {
  return useCallback(
    (rowIndex: number, colIndex: number, extendFrom?: CellPosition) => {
      if (rowCount === 0 || columnCount === 0) return
      const nextRow = Math.max(0, Math.min(rowCount - 1, rowIndex))
      const nextCol = Math.max(0, Math.min(columnCount - 1, colIndex))
      const next = { rowIndex: nextRow, colIndex: nextCol }
      setFocused(next)
      setGridSelection((prev) => ({
        anchor: extendFrom ? (prev?.anchor ?? extendFrom) : next,
        end: next,
      }))
      rowVirtualizer.scrollToIndex(layout?.itemByRow[nextRow] ?? nextRow, { align: 'auto' })
      if (nextCol >= pinnedCount) columnVirtualizer.scrollToIndex(nextCol, { align: 'auto' })
      requestAnimationFrame(() => {
        // An editor that opened in this frame keeps its own focus.
        if (editingRef.current) return
        const el = scrollRef.current?.querySelector<HTMLElement>(
          `[data-grid-cell="${nextRow}:${nextCol}"]`,
        )
        el?.focus({ preventScroll: true })
      })
    },
    [
      rowCount,
      columnCount,
      rowVirtualizer,
      columnVirtualizer,
      pinnedCount,
      layout,
      setGridSelection,
      setFocused,
      scrollRef,
      editingRef,
    ],
  )
}
