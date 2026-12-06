// M6-A02: change sets. A change is what one request wrote: read its diffs and
// undo it.
import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type Change,
  type ChangeDetail,
  getChange,
  type UndoConflict,
  type UndoResult,
  undoChange,
} from './generated'

export type { Change, ChangeDetail, UndoConflict, UndoResult }

const changeKey = (changeId: string) => ['change', changeId] as const

/** How many records' diffs a page of a change shows. */
const diffsPerPage = 50

/**
 * One change with its per-record diffs, a page at a time. While an undo runs
 * as a job, the change is read again every two seconds.
 */
export function useChange(changeId: string | undefined) {
  return useInfiniteQuery({
    queryKey: changeKey(changeId ?? ''),
    queryFn: ({ pageParam }) =>
      unwrap(
        getChange({
          path: { changeId: changeId ?? '' },
          query: { limit: diffsPerPage, cursor: pageParam || undefined },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: Boolean(changeId),
    refetchInterval: (query) =>
      query.state.data?.pages[0]?.change.state === 'running' ? 2000 : false,
  })
}

/** What an undo came to: it was done, or it was refused with the records in the way. */
export type UndoOutcome =
  | { kind: 'done'; result: UndoResult }
  | { kind: 'conflicts'; message: string; conflicts: UndoConflict[] }

/** Undoes a change. With `partial`, the records without a conflict are undone. */
export function useUndoChange(changeId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (partial: boolean): Promise<UndoOutcome> => {
      const answer = await undoChange({ path: { changeId }, body: { partial } })
      if (answer.response?.status === 409) {
        const body = answer.error as { detail?: string; conflicts?: UndoConflict[] } | undefined
        if (body?.conflicts?.length) {
          return { kind: 'conflicts', message: body.detail ?? '', conflicts: body.conflicts }
        }
      }
      return { kind: 'done', result: await unwrap(Promise.resolve(answer)) }
    },
    onSuccess: (outcome) => {
      if (outcome.kind !== 'done') return
      void queryClient.invalidateQueries({ queryKey: changeKey(changeId) })
      if (outcome.result.changeId) {
        void queryClient.invalidateQueries({ queryKey: changeKey(outcome.result.changeId) })
      }
      // An undo writes records, so every table view and record is out of date.
      void queryClient.invalidateQueries({ queryKey: ['records'] })
      void queryClient.invalidateQueries({ queryKey: ['record-details'] })
      void queryClient.invalidateQueries({ queryKey: ['trash'] })
    },
  })
}
