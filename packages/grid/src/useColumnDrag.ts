import { useCallback, useState } from 'react'
import { GUTTER_WIDTH } from './gridMetrics.ts'
import type { GridColumn } from './types.ts'

interface ColumnDragOptions {
  columns: readonly GridColumn[]
  widthsRef: { readonly current: Record<string, number> }
  defaultColumnWidth: number
  pinnedWidth: number
  scrollRef: { readonly current: HTMLElement | null }
  onColumnReorder?: (columnIds: string[]) => void
}

export interface ColumnDragState {
  fromIndex: number
  toIndex: number
  columnId: string
}

/** Pointer drag of a column header to a new position. */
export function useColumnDrag({
  columns,
  widthsRef,
  defaultColumnWidth,
  pinnedWidth,
  scrollRef,
  onColumnReorder,
}: ColumnDragOptions) {
  const [draggingCol, setDraggingCol] = useState<ColumnDragState | null>(null)

  // biome-ignore lint/correctness/useExhaustiveDependencies: scrollRef and widthsRef are refs read when the pointer moves
  const startColumnDrag = useCallback(
    (e: React.PointerEvent<HTMLElement>, col: GridColumn, colIndex: number) => {
      if (!onColumnReorder || e.button !== 0) return
      const target = e.target as HTMLElement | null
      if (target?.closest('button, input, select, a')) return

      const startX = e.clientX
      let active = false
      let latestTarget = colIndex

      const resolveDropIndex = (clientX: number): number => {
        const scroller = scrollRef.current
        if (!scroller) return colIndex
        const rect = scroller.getBoundingClientRect()
        const offset = clientX - rect.left - GUTTER_WIDTH
        const x = offset < pinnedWidth ? offset : offset + scroller.scrollLeft
        let acc = 0
        for (let i = 0; i < columns.length; i += 1) {
          const c = columns[i]
          if (!c) continue
          const w = widthsRef.current[c.id] ?? c.width ?? defaultColumnWidth
          if (x < acc + w / 2) {
            return i > colIndex ? i - 1 : i
          }
          acc += w
        }
        return columns.length - 1
      }

      const onMove = (moveEvent: PointerEvent) => {
        if (!active && Math.abs(moveEvent.clientX - startX) < 6) return
        active = true
        latestTarget = resolveDropIndex(moveEvent.clientX)
        setDraggingCol({ fromIndex: colIndex, toIndex: latestTarget, columnId: col.id })
      }

      const cleanup = () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onCancel)
        setDraggingCol(null)
      }

      const onUp = () => {
        const shouldReorder = active && latestTarget !== colIndex
        cleanup()
        if (!shouldReorder) return
        const ids = columns.map((c) => c.id)
        const [moved] = ids.splice(colIndex, 1)
        if (!moved) return
        ids.splice(latestTarget, 0, moved)
        onColumnReorder(ids)
      }

      const onCancel = () => cleanup()

      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onCancel)
    },
    [columns, defaultColumnWidth, onColumnReorder, pinnedWidth],
  )

  return { draggingCol, startColumnDrag }
}
