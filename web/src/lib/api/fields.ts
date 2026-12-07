import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap, unwrapEmpty } from './errors'
import {
  addSelectOption,
  cancelFieldConversion,
  confirmFieldConversion,
  createField,
  duplicateField,
  getFieldImpact,
  mergeSelectOptions,
  type PreviewFieldConversionInputBody,
  previewFieldConversion,
  reorderFields,
  trashField,
  type UpdateFieldInputBody,
  updateField,
} from './generated'
import { invalidateTableData, keys } from './keys'

export function useCreateField(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      name: string
      type: string
      description?: string
      options?: unknown
      required?: boolean
      unique?: boolean
      defaultValue?: unknown
    }) => unwrap(createField({ path: { tableId }, body: input })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useChangeField(tableId: string) {
  const queryClient = useQueryClient()
  const again = () => {
    void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    void invalidateTableData(queryClient, tableId)
  }
  const change = useMutation({
    mutationFn: async (input: { fieldId: string } & UpdateFieldInputBody) => {
      const { fieldId, ...changes } = input
      return unwrap(updateField({ path: { fieldId }, body: changes }))
    },
    onSuccess: again,
  })
  const remove = useMutation({
    mutationFn: async (fieldId: string) => {
      await unwrapEmpty(trashField({ path: { fieldId } }))
    },
    onSuccess: again,
  })
  return { change, remove }
}

export function useDuplicateField(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { fieldId: string; name?: string; copyValues?: boolean }) =>
      unwrap(
        duplicateField({
          path: { fieldId: input.fieldId },
          body: { name: input.name, copyValues: input.copyValues },
        }),
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void invalidateTableData(queryClient, tableId)
    },
  })
}

export function useReorderFields(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) =>
      unwrap(reorderFields({ path: { tableId }, body: { ids } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useFieldConversion(tableId: string) {
  const queryClient = useQueryClient()
  const preview = useMutation({
    mutationFn: (input: { fieldId: string } & PreviewFieldConversionInputBody) => {
      const { fieldId, ...body } = input
      return unwrap(previewFieldConversion({ path: { fieldId }, body }))
    },
  })
  const confirm = useMutation({
    mutationFn: (input: { fieldId: string; token: string } & PreviewFieldConversionInputBody) => {
      const { fieldId, ...body } = input
      return unwrap(confirmFieldConversion({ path: { fieldId }, body }))
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void invalidateTableData(queryClient, tableId)
    },
  })
  // #79: a conversion that runs in the background can be cancelled until the swap.
  const cancel = useMutation({
    mutationFn: (fieldId: string) => unwrap(cancelFieldConversion({ path: { fieldId } })),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
    },
  })
  return { preview, confirm, cancel }
}

/** What depends on a field, directly and through other dependent fields. A preview may be stale, so it is fetched again every time it is shown. */
export function useFieldImpact(fieldId: string | undefined) {
  return useQuery({
    queryKey: keys.fieldImpact(fieldId ?? ''),
    queryFn: async () => unwrap(getFieldImpact({ path: { fieldId: fieldId ?? '' } })),
    enabled: fieldId !== undefined,
    staleTime: 0,
  })
}

export function useAddSelectOption(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: { fieldId: string; name: string; color?: string }) =>
      unwrap(
        addSelectOption({
          path: { fieldId: input.fieldId },
          body: { name: input.name, color: input.color },
        }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.table(tableId) }),
  })
}

export function useMergeSelectOptions(tableId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      fieldId: string
      sourceOptionIds: string[]
      targetOptionId: string
      expectedOptions?: Record<string, unknown>
    }) =>
      unwrap(
        mergeSelectOptions({
          path: { fieldId: input.fieldId },
          body: {
            sourceOptionIds: input.sourceOptionIds,
            targetOptionId: input.targetOptionId,
            expectedOptions: input.expectedOptions,
          },
        }),
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.table(tableId) })
      void invalidateTableData(queryClient, tableId)
    },
  })
}
