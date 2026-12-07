import { useCallback, useEffect, useRef, useState } from 'react'
import { clampWidth, computeAutoFitWidth } from './gridMetrics.ts'
import type { GridColumn, GridRow } from './types.ts'

interface ColumnSizingOptions {
  columns: readonly GridColumn[]
  rows: readonly GridRow[]
  defaultColumnWidth: number
  onColumnResize?: (columnId: string, width: number) => void
  /** Re-measures the column virtualiser after a width changed. */
  measureColumns: () => void
}

export interface ResizeState {
  columnId: string
  colIndex: number
  width: number
}

/** Local column width overrides and the pointer and keyboard resize of a column. */
export function useColumnSizing({
  columns,
  rows,
  defaultColumnWidth,
  onColumnResize,
  measureColumns,
}: ColumnSizingOptions) {
  const [widths, setWidths] = useState<Record<string, number>>({})
  const widthsRef = useRef<Record<string, number>>({})
  const [resizing, setResizing] = useState<ResizeState | null>(null)

  // Keep widthsRef in sync with local resize state so TanStack Virtual's
  // estimateSize callback always reads the latest width synchronously.
  widthsRef.current = widths

  // Drop local override once the persisted column width catches up.
  useEffect(() => {
    setWidths((prev) => {
      let changed = false
      const next: Record<string, number> = {}
      for (const [id, w] of Object.entries(prev)) {
        const col = columns.find((c) => c.id === id)
        if (!col || col.width === w) {
          changed = true
          continue
        }
        next[id] = w
      }
      return changed ? next : prev
    })
  }, [columns])

  const columnsRef = useRef(columns)
  columnsRef.current = columns

  const getColumnWidth = useCallback(
    (index: number) => {
      const col = columnsRef.current[index]
      if (!col) return defaultColumnWidth
      return widthsRef.current[col.id] ?? col.width ?? defaultColumnWidth
    },
    [defaultColumnWidth],
  )

  const applyColumnWidth = useCallback(
    (colId: string, nextWidth: number, persist: boolean) => {
      const clamped = clampWidth(nextWidth)
      widthsRef.current = { ...widthsRef.current, [colId]: clamped }
      setWidths((prev) => ({ ...prev, [colId]: clamped }))
      measureColumns()
      if (persist) {
        onColumnResize?.(colId, clamped)
      }
      return clamped
    },
    [measureColumns, onColumnResize],
  )

  const autoFitColumn = useCallback(
    (col: GridColumn) => {
      const fitted = computeAutoFitWidth(col, rows)
      applyColumnWidth(col.id, fitted, true)
    },
    [rows, applyColumnWidth],
  )

  const startResize = useCallback(
    (
      e: React.PointerEvent<HTMLButtonElement>,
      col: GridColumn,
      colIndex: number,
      initialWidth: number,
    ) => {
      if (e.button !== 0) return
      e.preventDefault()
      e.stopPropagation()

      const handle = e.currentTarget
      const pointerId = e.pointerId
      try {
        handle.setPointerCapture?.(pointerId)
      } catch {
        // Ignore in synthetic environments without active pointer.
      }

      const startX = e.clientX
      let latest = initialWidth
      setResizing({ columnId: col.id, colIndex, width: initialWidth })

      const onMove = (moveEvent: PointerEvent) => {
        latest = clampWidth(initialWidth + moveEvent.clientX - startX)
        widthsRef.current = { ...widthsRef.current, [col.id]: latest }
        setWidths((prev) => ({ ...prev, [col.id]: latest }))
        setResizing({ columnId: col.id, colIndex, width: latest })
        measureColumns()
      }

      const finish = (commit: boolean) => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onCancel)
        try {
          if (handle.hasPointerCapture?.(pointerId)) {
            handle.releasePointerCapture(pointerId)
          }
        } catch {
          // Ignore if capture was already released.
        }
        setResizing(null)
        measureColumns()
        if (commit && latest !== initialWidth) {
          onColumnResize?.(col.id, latest)
        }
      }

      const onUp = () => finish(true)
      const onCancel = () => {
        widthsRef.current = { ...widthsRef.current, [col.id]: initialWidth }
        setWidths((prev) => ({ ...prev, [col.id]: initialWidth }))
        finish(false)
      }

      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onCancel)
    },
    [onColumnResize, measureColumns],
  )

  const handleResizeKeyDown = useCallback(
    (e: React.KeyboardEvent, col: GridColumn, currentWidth: number) => {
      const step = e.shiftKey ? 48 : 16
      if (e.key === 'ArrowRight') {
        e.preventDefault()
        e.stopPropagation()
        applyColumnWidth(col.id, currentWidth + step, true)
      } else if (e.key === 'ArrowLeft') {
        e.preventDefault()
        e.stopPropagation()
        applyColumnWidth(col.id, currentWidth - step, true)
      } else if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault()
        e.stopPropagation()
        autoFitColumn(col)
      }
    },
    [applyColumnWidth, autoFitColumn],
  )

  return {
    widths,
    widthsRef,
    resizing,
    getColumnWidth,
    autoFitColumn,
    startResize,
    handleResizeKeyDown,
  }
}
