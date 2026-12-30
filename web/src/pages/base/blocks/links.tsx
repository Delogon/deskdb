import { useQueries } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ExternalLink, Eye, FileText, Table2 } from 'lucide-react'
import type { ReactNode } from 'react'
import { buttonQuiet, focusRing } from '../../../components/ui'
import { getPage, pageKeys } from '../../../lib/api/pages'
import { useBaseOverview } from '../../../lib/api/queries'
import { useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { safeHref } from '../pageMarkdown'
import { useBlockPage } from './context'
import type { BlockProps } from './schema.gen'
import type { BlockComponentProps } from './types'

export const grows = true

type Item = BlockProps['links']['items'][number]

export default function LinksBlock({ props }: BlockComponentProps<'links'>) {
  const { t } = useI18n()
  const text = usePageText()
  const { baseId } = useBlockPage()
  const items = props.items ?? []
  const overview = useBaseOverview(
    items.some((item) => item.tableId || item.viewId) ? baseId : undefined,
  )
  const tables = overview.data?.tables ?? []
  const pageIds = [...new Set(items.flatMap((item) => (item.pageId ? [item.pageId] : [])))]
  const pages = useQueries({
    queries: pageIds.map((id) => ({
      queryKey: pageKeys.page(id),
      queryFn: () => getPage(id),
      retry: false,
    })),
  })

  const buttons = props.style === 'buttons'
  const className = buttons
    ? `${buttonQuiet} min-h-9 max-w-full`
    : `inline-flex min-h-8 max-w-full items-center gap-2 rounded-md text-sm text-[var(--db-accent)] hover:underline ${focusRing}`
  const content = (icon: ReactNode, label: string) => (
    <>
      <span aria-hidden="true" className="shrink-0">
        {icon}
      </span>
      <span className="min-w-0 break-words">{label}</span>
    </>
  )
  const icon = 'h-4 w-4'

  // What a link opens may be hidden from the viewer. Such a link is left out,
  // label and all, so that it says nothing about what it pointed at.
  const link = (item: Item): ReactNode => {
    if (item.pageId) {
      const page = pages[pageIds.indexOf(item.pageId)]?.data
      return page ? (
        <Link
          to="/bases/$baseId/pages/$pageId"
          params={{ baseId: page.baseId, pageId: page.id }}
          className={className}
        >
          {content(<FileText className={icon} />, item.label || page.name)}
        </Link>
      ) : null
    }
    if (item.tableId) {
      const table = tables.find((candidate) => candidate.id === item.tableId)
      return table ? (
        <Link
          to="/bases/$baseId/tables/$tableId"
          params={{ baseId, tableId: table.id }}
          className={className}
        >
          {content(<Table2 className={icon} />, item.label || table.name)}
        </Link>
      ) : null
    }
    if (item.viewId) {
      const table = tables.find((candidate) => candidate.views?.some((v) => v.id === item.viewId))
      const view = table?.views?.find((v) => v.id === item.viewId)
      return table && view ? (
        <Link
          to="/bases/$baseId/tables/$tableId/views/$viewId"
          params={{ baseId, tableId: table.id, viewId: view.id }}
          className={className}
        >
          {content(<Eye className={icon} />, item.label || view.name)}
        </Link>
      ) : null
    }
    const href = safeHref(item.url)
    return href?.external ? (
      <a href={href.href} target="_blank" rel="noopener noreferrer" className={className}>
        {content(<ExternalLink className={icon} />, item.label || href.href)}
      </a>
    ) : null
  }

  const loading = overview.isLoading || pages.some((page) => page.isLoading)
  const shown = items.flatMap((item, index) => {
    const element = link(item)
    // biome-ignore lint/suspicious/noArrayIndexKey: the items have no id and never reorder
    return element ? [<li key={index}>{element}</li>] : []
  })
  if (shown.length === 0) {
    return (
      <p className="flex min-h-12 items-center text-sm text-[var(--db-text-muted)]">
        {loading ? t.loading : text.pageNotAvailable}
      </p>
    )
  }
  return (
    <ul
      className={
        buttons
          ? 'flex min-h-12 flex-wrap items-center gap-2'
          : 'flex min-h-12 flex-col justify-center'
      }
    >
      {shown}
    </ul>
  )
}
