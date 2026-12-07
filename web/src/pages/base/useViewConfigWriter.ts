import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useRef } from 'react'
import { useToast } from '../../components/Toast'
import { describe as describeError } from '../../lib/api/errors'
import { keys, type Table, useUpdateView, type View } from '../../lib/api/queries'
import { type ViewConfig, viewConfigFor } from '../../lib/viewConfig'

/**
 * Writes to the open view. Writes go one after the other, so two quick edits
 * never overwrite each other, and a config edit starts from the latest cached
 * config of the view (not the rendered one), cleaned for the table as it is.
 */
export function useViewConfigWriter(tableId: string | undefined, view: View | undefined) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const updateView = useUpdateView(tableId ?? '')
  const queue = useRef(Promise.resolve())

  const updateConfig = useCallback(
    (edit: (config: ViewConfig) => ViewConfig, showError = true) => {
      if (!view || view.locked || !tableId) return
      const viewId = view.id
      const write = queue.current.then(async () => {
        const table = queryClient.getQueryData<Table>(keys.table(tableId))
        const current = table?.views?.find((item) => item.id === viewId)
        if (!current || current.locked) return
        await updateView.mutateAsync({
          viewId,
          config: edit(viewConfigFor(current.config, table?.fields ?? [])),
        })
      })
      queue.current = write.catch((err) => {
        if (showError) notify(describeError(err), 'error')
      })
      return write
    },
    [tableId, view, queryClient, updateView, notify],
  )

  const updateMetadata = async (input: { viewId: string; name?: string; locked?: boolean }) => {
    const result = queue.current.then(() => updateView.mutateAsync(input))
    queue.current = result.then(
      () => undefined,
      () => undefined,
    )
    await result
  }

  return { updateConfig, updateMetadata, saving: updateView.isPending }
}
