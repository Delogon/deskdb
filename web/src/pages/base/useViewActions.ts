import { useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouter } from '@tanstack/react-router'
import { useToast } from '../../components/Toast'
import { keys, type Table, useManageViews, type View } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'
import { readViewState, viewStateKey } from '../../lib/viewLocation'
import { publishViewLink, revokeViewLink } from './viewLinks'

/** What the view switcher does: open, create, rename, duplicate, order, lock, trash and share views. */
export function useViewActions({
  baseId,
  tableId,
  routeViewId,
  views,
  activeViewId,
  userId,
  linkedScroll,
  selectedRows,
  writeMetadata,
}: {
  baseId: string
  tableId: string | undefined
  /** The view the address names; none while the first one is still being opened. */
  routeViewId: string | undefined
  views: readonly View[] | null | undefined
  activeViewId: string | undefined
  userId: string | undefined
  linkedScroll: string | undefined
  selectedRows: ReadonlySet<string>
  writeMetadata: (input: { viewId: string; name?: string; locked?: boolean }) => Promise<void>
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const navigate = useNavigate()
  const router = useRouter()
  const queryClient = useQueryClient()
  const manage = useManageViews(tableId ?? '')

  const open = (id: string) => {
    if (!tableId || id === routeViewId) return
    void navigate({
      to: '/bases/$baseId/tables/$tableId/views/$viewId',
      params: { baseId, tableId, viewId: id },
      search: {},
    })
  }

  return {
    pending: manage.isPending,
    open,
    create: async (name: string, type: View['kind'], personal: boolean) => {
      const view = await manage.mutateAsync({ kind: 'create', name, type, personal })
      if (view) open(view.id)
    },
    rename: (id: string, name: string) => writeMetadata({ viewId: id, name }),
    duplicate: async (id: string, name: string) => {
      const view = await manage.mutateAsync({ kind: 'duplicate', viewId: id, name })
      if (view) open(view.id)
    },
    move: async (view: View, offset: number) => {
      const group = (views ?? []).filter(({ personal }) => personal === view.personal)
      const index = group.findIndex(({ id }) => id === view.id)
      const ids = group.map(({ id }) => id)
      const adjacent = ids[index + offset]
      if (index < 0 || !adjacent) return
      ids[index] = adjacent
      ids[index + offset] = view.id
      await manage.mutateAsync({ kind: 'reorder', ids, personal: view.personal })
    },
    trash: async (id: string) => {
      await manage.mutateAsync({ kind: 'trash', viewId: id })
      if (id === activeViewId && tableId) {
        const remaining = queryClient.getQueryData<Table>(keys.table(tableId))?.views ?? []
        if (remaining[0]) open(remaining[0].id)
      }
    },
    lock: (view: View) => writeMetadata({ viewId: view.id, locked: !view.locked }),
    /** Copies a link that opens the view where the person is: scroll position and selection. */
    share: async (view: View) => {
      if (!tableId) return
      const key = viewStateKey(userId ?? '', view.id)
      const current = view.id === activeViewId
      const scroll = readViewState(key, 'scroll', current ? linkedScroll : undefined)
      const selection = current ? [...selectedRows].join(',') : readViewState(key, 'selection')
      const location = router.buildLocation({
        to: '/bases/$baseId/tables/$tableId/views/$viewId',
        params: { baseId, tableId, viewId: view.id },
        search: { scroll, selection: selection || undefined },
      })
      await navigator.clipboard.writeText(new URL(location.href, window.location.origin).href)
      notify(t.viewLinkCopied)
    },
    publishLink: (view: View) => publishViewLink(view, notify),
    revokeLink: (view: View) => revokeViewLink(view, notify),
  }
}
