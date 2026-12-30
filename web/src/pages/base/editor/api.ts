// The page endpoints that only the editor needs.
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ApiError, unwrap } from '../../../lib/api/errors'
import {
  getPageVersion,
  listPageBlocks,
  listPages,
  listPageVersions,
  type PageBlockInfo,
  type PageUpdateInput,
  restorePageVersion,
  updatePage,
} from '../../../lib/api/generated'
import { type Page, type PageDocument, type PageProblem, pageKeys } from '../../../lib/api/pages'

export type BlockInfo = PageBlockInfo

/** A save that was refused because of what is wrong with the document. */
export class PageProblemsError extends ApiError {
  readonly list: readonly PageProblem[]
  constructor(message: string, list: readonly PageProblem[]) {
    super(422, message)
    this.name = 'PageProblemsError'
    this.list = list
  }
}

/** Writes a page. A document with problems throws a PageProblemsError. */
export async function savePage(pageId: string, body: PageUpdateInput): Promise<Page> {
  const answer = await updatePage({ path: { pageId }, body })
  const refusal = answer.error as { problems?: unknown; detail?: string } | undefined
  if (answer.response?.status === 422 && Array.isArray(refusal?.problems)) {
    throw new PageProblemsError(refusal.detail ?? '', refusal.problems as PageProblem[])
  }
  return unwrap(Promise.resolve(answer)) as Promise<Page>
}

/** What is wrong with a document that is not saved. */
export async function checkPage(pageId: string, document: PageDocument): Promise<PageProblem[]> {
  const page = await unwrap(
    updatePage({ path: { pageId }, query: { dryRun: true }, body: { document } }),
  )
  return page.problems ?? []
}

/** The kinds of block with the JSON Schema of their properties. */
export function useBlockCatalogue() {
  return useQuery({
    queryKey: ['page-blocks'],
    queryFn: async () => (await unwrap(listPageBlocks())).blocks,
    staleTime: Number.POSITIVE_INFINITY,
  })
}

/** The pages of the base that a link can open. */
export function useBasePages(baseId: string) {
  return useQuery({
    queryKey: ['page-list', baseId],
    queryFn: async () => (await unwrap(listPages({ path: { baseId } }))).pages,
  })
}

/** The history of a page. Its key is under the page's, so that a change reads it again. */
export function usePageVersions(pageId: string) {
  return useInfiniteQuery({
    queryKey: [...pageKeys.page(pageId), 'versions'],
    queryFn: ({ pageParam }) =>
      unwrap(
        listPageVersions({
          path: { pageId },
          query: { cursor: pageParam || undefined, limit: 20 },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor,
  })
}

export function usePageVersion(pageId: string, version: number | undefined) {
  return useQuery({
    queryKey: ['page-version', pageId, version],
    queryFn: () => unwrap(getPageVersion({ path: { pageId, version: version ?? 0 } })),
    enabled: version !== undefined,
    staleTime: Number.POSITIVE_INFINITY,
  })
}

export function restoreVersion(pageId: string, version: number): Promise<Page> {
  return unwrap(restorePageVersion({ path: { pageId, version } })) as Promise<Page>
}
