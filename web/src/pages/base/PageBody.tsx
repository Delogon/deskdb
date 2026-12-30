// The blocks of a page on their grid, with the variables and data of one visit.
import { useCallback, useMemo, useState } from 'react'
import type { Page, PageBlock, PageDocument } from '../../lib/api/pages'
import { useSession } from '../../lib/api/queries'
import { type PageMessages, usePageText } from '../../locales/pages'
import { BlockHost } from './BlockHost'
import { BlockPageContext } from './blocks/context'
import {
  builtinVariables,
  coerceVariable,
  type PageSearch,
  pickKey,
  readVariables,
  resolvePeople,
  unpickedVariables,
  writeVariable,
} from './pageVariables'
import { usePageData } from './usePageData'
import { usePageRealtime } from './usePageRealtime'

/** The order in which a page is read: by row, then from the left. */
export function readingOrder(blocks: readonly PageBlock[]): PageBlock[] {
  return [...blocks].sort((a, b) => a.y - b.y || a.x - b.x)
}

/** A name for every block's landmark; blocks of the same name are numbered. */
export function blockNames(blocks: readonly PageBlock[], text: PageMessages): string[] {
  const kinds: Record<string, string> = {
    heading: text.pageBlockHeading,
    text: text.pageBlockText,
    links: text.pageBlockLinks,
    form: text.pageBlockForm,
    filter: text.pageBlockFilter,
    totals: text.pageBlockTotals,
    list: text.pageBlockList,
    board: text.pageBlockBoard,
    record: text.pageBlockRecord,
    gallery: text.pageBlockGallery,
    view: text.pageBlockView,
    chart: text.pageBlockChart,
    metric: text.pageBlockMetric,
    button: text.pageBlockButton,
    divider: text.pageBlockDivider,
  }
  const seen = new Map<string, number>()
  return blocks.map(({ type, props }) => {
    const own = [props.title, props.label, type === 'heading' ? props.text : undefined].find(
      (value): value is string => typeof value === 'string' && value.trim() !== '',
    )
    const name = own ?? kinds[type] ?? text.pageBlockGeneric
    const count = (seen.get(name) ?? 0) + 1
    seen.set(name, count)
    return count > 1 ? `${name} ${count}` : name
  })
}

/** The variables of one visit, and what the blocks of a document share. */
export function useDocument(
  page: Pick<Page, 'id' | 'baseId'>,
  document: PageDocument,
  timeZone: string | undefined,
  search: PageSearch,
  onSearch: (change: (search: PageSearch) => PageSearch, push?: boolean) => void,
) {
  const { session } = useSession()
  const declared = useMemo(() => document.variables ?? [], [document.variables])
  const set = useMemo(() => readVariables(declared, search), [declared, search])
  const [openedAt] = useState(() => new Date())
  const variables = {
    ...builtinVariables(session?.user.id, timeZone, openedAt),
    ...resolvePeople(declared, set, session?.user.id),
  }
  const [picked, setPicked] = useState<ReadonlySet<string>>(() => new Set())
  const setVariable = useCallback(
    (name: string, value: unknown, copied = false, typing = false) => {
      const type = declared.find((variable) => variable.name === name)?.type
      if (type && !copied) {
        const key = pickKey(page.id, name, coerceVariable(type, value))
        setPicked((old) => new Set(old).add(key))
      }
      onSearch((current) => writeVariable(declared, current, name, value), !typing)
    },
    [onSearch, declared, page.id],
  )
  // As text, so that the context changes only when the names do.
  const unpicked = unpickedVariables(page.id, search, set, picked).join(' ')
  const hasTitle = document.blocks.some(
    (block) => block.type === 'heading' && block.props.level === 1,
  )
  const context = useMemo(
    () => ({
      baseId: page.baseId,
      pageId: page.id,
      headingOffset: hasTitle ? 0 : 1,
      declared,
      chosen: set,
      unpicked: new Set(unpicked.split(' ').filter(Boolean)),
    }),
    [page.baseId, page.id, declared, set, hasTitle, unpicked],
  )
  return { set, variables, setVariable, context }
}

export function PageBody({
  page,
  timeZone,
  search,
  onSearch,
}: {
  page: Page
  timeZone: string | undefined
  search: PageSearch
  onSearch: (change: (search: PageSearch) => PageSearch, push?: boolean) => void
}) {
  const text = usePageText()
  const { set, variables, setVariable, context } = useDocument(
    page,
    page.document,
    timeZone,
    search,
    onSearch,
  )
  const { query, refresh } = usePageData(page, set)
  usePageRealtime(page.baseId, page, query.data, refresh)
  const ignored = query.data?.ignoredVariables
  const stale = query.isPlaceholderData
  const answered = useMemo(() => ({ ...context, ignored, stale }), [context, ignored, stale])

  const blocks = readingOrder(page.document.blocks)
  const names = blockNames(blocks, text)

  if (blocks.length === 0) {
    return <p className="text-sm text-[var(--db-text-muted)]">{text.pageEmpty}</p>
  }
  return (
    <BlockPageContext.Provider value={answered}>
      <div className="flex flex-col gap-3 md:grid md:grid-cols-12 md:[grid-auto-rows:minmax(48px,auto)]">
        {blocks.map((block, index) => (
          <BlockHost
            // A new version of the page gives a broken block another chance.
            key={`${block.id}:${page.version}`}
            block={block}
            name={names[index] ?? block.id}
            result={query.data?.blocks[block.id]}
            dataFailed={query.isError || (query.isSuccess && !query.isPlaceholderData)}
            variables={variables}
            setVariable={setVariable}
            refresh={refresh}
            canEdit={page.canEdit}
            problems={(page.problems ?? []).filter((problem) => problem.blockId === block.id)}
          />
        ))}
      </div>
    </BlockPageContext.Provider>
  )
}
