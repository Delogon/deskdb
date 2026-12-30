import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { Pencil } from 'lucide-react'
import { lazy, Suspense, useCallback, useEffect, useState } from 'react'
import { AppShell } from '../../components/AppShell'
import { ConnectAgentModal } from '../../components/ConnectAgentModal'
import { Button, focusRing } from '../../components/ui'
import { describe as describeError, missing } from '../../lib/api/errors'
import { client } from '../../lib/api/generated/client.gen'
import { getPage, pageKeys } from '../../lib/api/pages'
import { useBase, useBases, useSession, useTables } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'
import { lazyDialog } from '../../lib/lazyDialog'
import { usePermissionsIn } from '../../lib/permissions'
import { useBaseRealtime, useWorkspaceRealtime } from '../../lib/realtime-context'
import { useMediaQuery } from '../../lib/useMediaQuery'
import { usePageText } from '../../locales/pages'
import { PageBody } from './PageBody'
import type { PageSearch } from './pageVariables'
import { TableTabBar } from './TableTabBar'
import { useTableCommands } from './useTableCommands'

const TableCreateDialog = lazyDialog(() =>
  import('../../components/TableCreateDialog').then((m) => m.TableCreateDialog),
)

// A chunk of its own: most people only read a page.
const PageEditor = lazy(() =>
  import('./editor/PageEditor').then((m) => ({ default: m.PageEditor })),
)

const noTable = async () => {}

/** A page of a base, under the header of the base. */
export function PagePage({
  baseId,
  pageId,
  search,
}: {
  baseId: string
  pageId: string
  search: PageSearch
}) {
  const { t } = useI18n()
  const text = usePageText()
  const navigate = useNavigate()
  const { session } = useSession()
  const baseQuery = useBase(baseId)
  const workspaceId = baseQuery.data?.workspaceId
  const bases = useBases(workspaceId)
  const base = bases.data?.find((b) => b.id === baseId) ?? baseQuery.data
  const permissions = usePermissionsIn(workspaceId, baseQuery.data)
  const tables = useTables(baseId)
  const tableCommands = useTableCommands(baseId, undefined, tables.data)
  useWorkspaceRealtime(workspaceId)
  useBaseRealtime(baseId)

  const query = useQuery({
    queryKey: pageKeys.page(pageId),
    queryFn: () => getPage(pageId),
    retry: (failures, error) => !missing(error) && failures < 2,
  })
  // A page under the address of another base is no page of this one.
  const page = query.data?.baseId === baseId ? query.data : undefined
  // Once it is gone or hidden, what was read before is not shown any more.
  const gone = missing(query.error) || Boolean(query.data && !page)

  // Record history says that what was written here was written on a page.
  useEffect(() => {
    const id = client.interceptors.request.use((request) => {
      request.headers.set('DeskDB-Source', 'page')
      return request
    })
    return () => client.interceptors.request.eject(id)
  }, [])

  useEffect(() => {
    document.title = [page?.name, base?.name, t.appName].filter(Boolean).join(' · ')
  }, [page?.name, base?.name, t.appName])

  const onSearch = useCallback(
    (change: (search: PageSearch) => PageSearch) =>
      void navigate({
        to: '/bases/$baseId/pages/$pageId',
        params: { baseId, pageId },
        search: (current) => change(current as PageSearch),
        replace: true,
        resetScroll: false,
      }),
    [navigate, baseId, pageId],
  )

  const stacked = !useMediaQuery('(min-width: 768px)')
  const [connecting, setConnecting] = useState(false)
  const setEditing = (on: boolean) =>
    onSearch(({ edit: _, ...rest }) => (on ? { ...rest, edit: 1 } : rest))
  const timeZone = session?.workspaces?.find((w) => w.id === workspaceId)?.timeZone

  return (
    <AppShell workspaceId={workspaceId} searchBaseId={baseId}>
      <TableTabBar
        baseId={baseId}
        base={base}
        tables={tables.data}
        permissions={permissions}
        canEditSchema={permissions.can('schema.edit')}
        presence={[]}
        tableIsEmpty={false}
        actions={{ pending: false, onRename: noTable, onDuplicate: noTable, onTrash: noTable }}
        onNewTable={() => tableCommands.setCreateOpen(true)}
      />
      {page?.canEdit && search.edit === 1 && !gone ? (
        <Suspense fallback={<p className="p-6 text-sm text-[var(--db-text-muted)]">{t.loading}</p>}>
          <PageEditor
            key={page.id}
            page={page}
            timeZone={timeZone}
            search={search}
            onSearch={onSearch}
            stacked={stacked}
            onConnectAgent={() => setConnecting(true)}
            onClose={() => setEditing(false)}
          />
        </Suspense>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          <div className="mx-auto w-full max-w-6xl px-3 py-4 md:px-6 md:py-6">
            {gone ? (
              <div className="space-y-2 text-sm">
                <p>{text.pageGone}</p>
                <Link
                  to="/bases/$baseId"
                  params={{ baseId }}
                  className={`rounded text-[var(--db-accent)] underline ${focusRing}`}
                >
                  {text.pageToBase}
                </Link>
              </div>
            ) : page ? (
              <>
                <h1 className="mb-4 flex items-center gap-2 break-words text-xl font-semibold">
                  {page.icon ? <span aria-hidden="true">{page.icon}</span> : null}
                  <span className="min-w-0 flex-1">{page.name}</span>
                  {page.canEdit ? (
                    <Button variant="quiet" onClick={() => setEditing(true)}>
                      <Pencil size={14} aria-hidden="true" />
                      {text.pageEdit}
                    </Button>
                  ) : null}
                </h1>
                <PageBody page={page} timeZone={timeZone} search={search} onSearch={onSearch} />
              </>
            ) : query.isError ? (
              <div role="alert" className="space-y-2 text-sm">
                <p>{describeError(query.error)}</p>
                <Button variant="quiet" onClick={() => void query.refetch()}>
                  {text.pageBlockRetry}
                </Button>
              </div>
            ) : (
              <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
            )}
          </div>
        </div>
      )}
      <ConnectAgentModal
        open={connecting}
        onClose={() => setConnecting(false)}
        workspaceId={workspaceId}
        baseId={baseId}
      />
      <TableCreateDialog
        open={tableCommands.createOpen}
        onClose={() => tableCommands.setCreateOpen(false)}
        onCreate={tableCommands.onCreate}
        pending={tableCommands.create.isPending}
        error={tableCommands.create.error ? describeError(tableCommands.create.error) : undefined}
      />
    </AppShell>
  )
}
