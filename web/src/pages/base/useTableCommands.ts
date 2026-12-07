import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { useToast } from '../../components/Toast'
import type { NewTableStorage } from '../../lib/api/generated'
import { type TableSummary, useCreateTable, useManageTables } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'

/**
 * The table-level actions of the page: create a table, and rename, duplicate
 * or trash the open one. They change the tables on the server and then take
 * the page where the change leads. A refusal is thrown to the dialog, which
 * stays open and says what the server said.
 */
export function useTableCommands(
  baseId: string,
  tableId: string | undefined,
  tables: readonly TableSummary[] | null | undefined,
) {
  const { t } = useI18n()
  const { notify } = useToast()
  const navigate = useNavigate()
  const create = useCreateTable(baseId)
  const manage = useManageTables(baseId)
  const [createOpen, setCreateOpen] = useState(false)

  return {
    createOpen,
    setCreateOpen,
    create,
    pending: manage.isPending,
    onCreate: async (name: string, storage?: NewTableStorage) => {
      try {
        const created = await create.mutateAsync({ name, storage })
        setCreateOpen(false)
        notify(t.tableCreated)
        await navigate({
          to: '/bases/$baseId/tables/$tableId',
          params: { baseId, tableId: created.id },
        })
      } catch {
        // Said in the dialog.
      }
    },
    rename: async (name: string) => {
      if (!tableId) return
      await manage.mutateAsync({ kind: 'rename', tableId, name })
      notify(t.tableRenamed)
    },
    duplicate: async (name: string | undefined, includeRecords: boolean) => {
      if (!tableId) return
      const copy = await manage.mutateAsync({ kind: 'duplicate', tableId, name, includeRecords })
      notify(t.tableDuplicated)
      if (copy) {
        await navigate({
          to: '/bases/$baseId/tables/$tableId',
          params: { baseId, tableId: copy.id },
        })
      }
    },
    trash: async () => {
      if (!tableId) return
      await manage.mutateAsync({ kind: 'trash', tableId })
      notify(t.tableTrashed, 'info')
      // Open the next table of the base, or the overview when this was the last.
      const next = (tables ?? []).find((tbl) => tbl.id !== tableId)
      if (next) {
        await navigate({
          to: '/bases/$baseId/tables/$tableId',
          params: { baseId, tableId: next.id },
        })
      } else {
        await navigate({ to: '/bases/$baseId', params: { baseId } })
      }
    },
  }
}
