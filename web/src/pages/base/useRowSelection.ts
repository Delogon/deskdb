import type { GridRow } from '@deskdb/grid'
import { useEffect, useMemo, useState } from 'react'
import { useToast } from '../../components/Toast'
import type { Filter } from '../../lib/api/generated'
import { useStartBulk } from '../../lib/api/largeTable'
import { useI18n } from '../../lib/i18n'
import type { useRecordEditing } from '../../lib/useRecordEditing'
import { readViewState, saveViewState, selectedIDs } from '../../lib/viewLocation'

/**
 * The rows the person has selected, kept per view so a reload or a shared
 * link gets them back, and what can be done with them: delete, duplicate,
 * edit, and on a large table do the same to every row a filter matches.
 */
export function useRowSelection({
  tableId,
  viewportKey,
  linkedSelection,
  rows,
  hasMoreRows,
  canWrite,
  writableColumns,
  query,
  recordEdits,
}: {
  tableId: string | undefined
  viewportKey: string
  linkedSelection: string | undefined
  rows: readonly GridRow[]
  hasMoreRows: boolean
  canWrite: boolean
  /** Columns a duplicate copies the values of, with the link fields that cannot be copied. */
  writableColumns: readonly { id: string; link?: { relation?: string } }[]
  query: { filter?: Filter; search?: string; searchFieldIds?: string[] }
  recordEdits: Pick<ReturnType<typeof useRecordEditing>, 'discard' | 'insert'>
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const selectionKey = linkedSelection ? `${viewportKey}:${linkedSelection}` : viewportKey
  const [state, setState] = useState<{ key: string; ids: Set<string> }>({ key: '', ids: new Set() })
  const startingSelection = useMemo(
    () => new Set(selectedIDs(readViewState(viewportKey, 'selection', linkedSelection))),
    [viewportKey, linkedSelection],
  )
  const selectedRows = state.key === selectionKey ? state.ids : startingSelection
  const setSelectedRows = (ids: Set<string>) => {
    setState({ key: selectionKey, ids })
    if (viewportKey) saveViewState(viewportKey, 'selection', [...ids].join(','), linkedSelection)
  }

  const [selectedByFilter, setSelectedByFilter] = useState(false)
  const [bulkJobId, setBulkJobId] = useState<string>()
  const startBulk = useStartBulk(tableId ?? '')
  const allLoadedSelected = rows.length > 0 && selectedRows.size === rows.length
  useEffect(() => {
    if (!allLoadedSelected) setSelectedByFilter(false)
  }, [allLoadedSelected])

  const bulkRows = useMemo(
    () => rows.filter((row) => selectedRows.has(row.id)),
    [rows, selectedRows],
  )
  const clear = () => {
    setSelectedRows(new Set())
    setSelectedByFilter(false)
  }

  return {
    selectedRows,
    setSelectedRows,
    bulkRows,
    bulkJobId,
    closeJob: () => setBulkJobId(undefined),
    offerSelectAll: canWrite && allLoadedSelected && hasMoreRows,
    byFilter: selectedByFilter && allLoadedSelected,
    selectByFilter: setSelectedByFilter,
    clear,
    deleteSelected: async () => {
      if (!tableId || bulkRows.length === 0) return
      await recordEdits.discard(bulkRows.map(({ id }) => id))
      setSelectedRows(new Set())
      notify(t.recordsDeleted, 'info')
    },
    duplicateSelected: async () => {
      if (!tableId || bulkRows.length === 0) return
      await recordEdits.insert(
        bulkRows.map((row) =>
          Object.fromEntries(
            writableColumns.flatMap(({ id, link }) =>
              // A one-to-many link would be claimed twice, which the server refuses.
              link?.relation === 'oneToMany' || !Object.hasOwn(row.values, id)
                ? []
                : [[id, row.values[id]]],
            ),
          ),
        ),
      )
      notify(t.gridBulkDuplicated)
    },
    startFilterJob: async (kind: 'update' | 'delete', values?: Record<string, unknown>) => {
      if (!tableId) return
      const job = await startBulk.mutateAsync({ kind, ...query, values })
      setBulkJobId(job.id)
      clear()
      notify(t.largeBulkStarted, 'info')
    },
  }
}
