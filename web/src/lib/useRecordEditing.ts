import type { GridCellEdit } from '@datenbank/grid'
import { type InfiniteData, useQueryClient } from '@tanstack/react-query'
import { useReducer, useRef } from 'react'
import { describe as describeError } from './api/errors'
import type { RecordsPage } from './api/generated'
import {
  type Record as ApiRecord,
  keys,
  recordOptions,
  useCreateRecords,
  useDeleteRecords,
  useRestoreRecords,
  useUpdateRecords,
} from './api/queries'

type Values = Record<string, unknown>
type Patch = { id: string; values: Values }
type HistoryEntry =
  | { kind: 'edit'; before: Patch[]; after: Patch[] }
  | { kind: 'create' | 'delete'; rows: string[]; trash: string[] }

interface FailedEdit {
  edits: GridCellEdit[]
  message: string
}

interface TableHistory {
  past: HistoryEntry[]
  future: HistoryEntry[]
  failures: FailedEdit[]
}

const historyLimit = 100
const emptyHistory: TableHistory = { past: [], future: [], failures: [] }
export const cellKey = ({ rowId, columnId }: GridCellEdit) => `${rowId}:${columnId}`

function patchesFor(edits: GridCellEdit[]): Patch[] {
  const valuesById = new Map<string, Values>()
  for (const { rowId, columnId, value } of edits) {
    let values = valuesById.get(rowId)
    if (!values) {
      values = {}
      valuesById.set(rowId, values)
    }
    values[columnId] = value ?? null
  }
  return [...valuesById].map(([id, values]) => ({ id, values }))
}

export function useRecordEditing(tableId: string, batchLimitMessage: string) {
  const queryClient = useQueryClient()
  const create = useCreateRecords(tableId)
  const update = useUpdateRecords(tableId)
  const remove = useDeleteRecords(tableId)
  const restore = useRestoreRecords(tableId)
  const queue = useRef(Promise.resolve())
  const tables = useRef(new Map<string, TableHistory>())
  const [, refresh] = useReducer((version: number) => version + 1, 0)
  const state = tables.current.get(tableId) ?? emptyHistory

  const change = (apply: (current: TableHistory) => TableHistory) => {
    tables.current.set(tableId, apply(tables.current.get(tableId) ?? emptyHistory))
    refresh()
  }

  const run = <T>(task: () => Promise<T>): Promise<T> => {
    const result = queue.current.then(task)
    queue.current = result.then(
      () => undefined,
      () => undefined,
    )
    return result
  }

  const push = (entry: HistoryEntry) => {
    change((current) => ({
      ...current,
      past: [...current.past, entry].slice(-historyLimit),
      future: [],
    }))
  }

  const clearFailures = (matches: (edit: GridCellEdit) => boolean) => {
    change((current) => ({
      ...current,
      failures: current.failures.flatMap((failure) => {
        const edits = failure.edits.filter((edit) => !matches(edit))
        if (edits.length === 0) return []
        return edits.length === failure.edits.length ? [failure] : [{ ...failure, edits }]
      }),
    }))
  }

  const edit = (edits: GridCellEdit[]) =>
    run(async () => {
      if (!tableId || edits.length === 0) return
      const after = patchesFor(edits)
      if (after.length > 500) throw new Error(batchLimitMessage)
      const keysToClear = new Set(edits.map(cellKey))
      clearFailures((item) => keysToClear.has(cellKey(item)))

      const rows = new Map(
        after.map(({ id }) => [id, queryClient.getQueryData<ApiRecord>(keys.record(tableId, id))]),
      )
      for (const [, result] of queryClient.getQueriesData<InfiniteData<RecordsPage, string>>({
        queryKey: keys.records(tableId),
        type: 'active',
      })) {
        for (const page of result?.pages ?? []) {
          for (const row of page.records ?? []) {
            if (rows.has(row.id) && !rows.get(row.id)) rows.set(row.id, row)
          }
        }
      }
      try {
        const before: Patch[] = []
        for (const { id, values } of after) {
          const previous =
            rows.get(id) ?? (await queryClient.fetchQuery(recordOptions(tableId, id)))
          before.push({
            id,
            values: Object.fromEntries(
              Object.keys(values).map((field) => [field, previous.values?.[field] ?? null]),
            ),
          })
        }
        await update.mutateAsync(after)
        push({ kind: 'edit', before, after })
      } catch (error) {
        change((current) => ({
          ...current,
          failures: [...current.failures, { edits, message: describeError(error) }],
        }))
        throw error
      }
    })

  const insert = (values: Values[], formViewId?: string) =>
    run(async () => {
      if (!tableId || values.length === 0) return []
      if (values.length > 500) throw new Error(batchLimitMessage)
      const records = await create.mutateAsync({
        records: values.map((value) => ({ values: value })),
        formViewId,
      })
      const ids = (records ?? []).map(({ id }) => id)
      if (ids.length) push({ kind: 'create', rows: ids, trash: [] })
      return ids
    })

  const discard = (rows: string[]) =>
    run(async () => {
      if (!tableId || rows.length === 0) return
      const response = await remove.mutateAsync(rows)
      if (response.trashIds?.length) {
        const removed = new Set(rows)
        clearFailures(({ rowId }) => removed.has(rowId))
        push({ kind: 'delete', rows, trash: response.trashIds })
      }
    })

  const move = (redo: boolean) =>
    run(async () => {
      const history = tables.current.get(tableId)
      const source = redo ? 'future' : 'past'
      const destination = redo ? 'past' : 'future'
      const entry = history?.[source].at(-1)
      if (!entry) return

      let next = entry
      if (entry.kind === 'edit') {
        const patches = redo ? entry.after : entry.before
        await update.mutateAsync(patches)
        const affected = new Map(patches.map(({ id, values }) => [id, values]))
        clearFailures(({ rowId, columnId }) => Object.hasOwn(affected.get(rowId) ?? {}, columnId))
      } else if ((entry.kind === 'create') === redo) {
        const items = await restore.mutateAsync(entry.trash)
        next = { ...entry, rows: (items ?? []).map(({ objectId }) => objectId) }
      } else {
        const response = await remove.mutateAsync(entry.rows)
        next = { ...entry, trash: response.trashIds ?? [] }
        const removed = new Set(entry.rows)
        clearFailures(({ rowId }) => removed.has(rowId))
      }
      change((current) => ({
        ...current,
        [source]: current[source].slice(0, -1),
        [destination]: [...current[destination], next],
      }))
    })

  return {
    edit,
    insert,
    discard,
    move,
    canUndo: state.past.length > 0,
    canRedo: state.future.length > 0,
    failures: state.failures,
    revert: (failure: FailedEdit) => {
      change((current) => ({
        ...current,
        failures: current.failures.filter((item) => item !== failure),
      }))
    },
    creating: create.isPending,
    saving: create.isPending || update.isPending || remove.isPending || restore.isPending,
  }
}
