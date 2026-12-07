import { useMutation, useQueryClient } from '@tanstack/react-query'
import { unwrap, unwrapEmpty } from './errors'
import {
  createView,
  duplicateView,
  reorderViews,
  type Table,
  trashView,
  updateView,
  type View,
} from './generated'
import { keys } from './keys'

export function useUpdateView(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      viewId: string
      name?: string
      config?: unknown
      locked?: boolean
    }) => {
      const { viewId, ...body } = input
      return unwrap(updateView({ path: { viewId }, body }))
    },
    onMutate: async (input) => {
      await queryClient.cancelQueries({ queryKey: keys.table(tableId) })
      const previous = queryClient.getQueryData<Table>(keys.table(tableId))
      if (previous) {
        queryClient.setQueryData<Table>(keys.table(tableId), {
          ...previous,
          views: (previous.views ?? []).map((v) =>
            v.id === input.viewId
              ? {
                  ...v,
                  ...(input.name !== undefined ? { name: input.name } : {}),
                  ...(input.config !== undefined ? { config: input.config } : {}),
                  ...(input.locked !== undefined ? { locked: input.locked } : {}),
                }
              : v,
          ),
        })
      }
      return { previous }
    },
    onError: (_err, _input, context) => {
      if (context?.previous) {
        queryClient.setQueryData(keys.table(tableId), context.previous)
      }
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<Table>(keys.table(tableId), (prev) =>
        prev
          ? {
              ...prev,
              views: (prev.views ?? []).map((v) => (v.id === updated.id ? updated : v)),
            }
          : prev,
      )
    },
  })
}

type ViewManagementAction =
  | { kind: 'create'; name: string; type: View['kind']; personal: boolean }
  | { kind: 'duplicate'; viewId: string; name: string }
  | { kind: 'reorder'; ids: string[]; personal: boolean }
  | { kind: 'trash'; viewId: string }

export function useManageViews(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (action: ViewManagementAction) => {
      switch (action.kind) {
        case 'create':
          return unwrap(
            createView({
              path: { tableId },
              body: { name: action.name, kind: action.type, personal: action.personal },
            }),
          )
        case 'duplicate':
          return unwrap(
            duplicateView({ path: { viewId: action.viewId }, body: { name: action.name } }),
          )
        case 'reorder': {
          await unwrapEmpty(
            reorderViews({
              path: { tableId },
              body: { ids: action.ids, personal: action.personal },
            }),
          )
          return undefined
        }
        case 'trash': {
          await unwrapEmpty(trashView({ path: { viewId: action.viewId } }))
          return undefined
        }
      }
    },
    onSuccess: (_view, action) => {
      if (action.kind === 'trash') void queryClient.invalidateQueries({ queryKey: ['trash'] })
      return queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
    onError: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}
