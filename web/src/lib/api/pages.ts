// The page endpoints a page needs while it is shown.
import { unwrap } from './errors'
import {
  type Page as GeneratedPage,
  type PageBlock as GeneratedPageBlock,
  type PageData as GeneratedPageData,
  type PageDocument as GeneratedPageDocument,
  getPage as requestPage,
  readPageData as requestPageData,
} from './generated'

export type { PageProblem, PageVariable } from './generated'

/** A block; its props are an object that the block's type describes. */
export type PageBlock = Omit<GeneratedPageBlock, 'props'> & { props: Record<string, unknown> }
export type PageDocument = Omit<GeneratedPageDocument, 'blocks'> & { blocks: PageBlock[] }
export type Page = Omit<GeneratedPage, 'document'> & { document: PageDocument }

/** What the server answers for one data block. The rest depends on the block. */
export type BlockResult = GeneratedPageData['blocks'][string]
export type PageData = GeneratedPageData

export const pageKeys = {
  page: (pageId: string) => ['page', pageId] as const,
  data: (pageId: string) => ['page-data', pageId] as const,
  more: (pageId: string) => ['page-more', pageId] as const,
}

export function getPage(pageId: string): Promise<Page> {
  return unwrap(requestPage({ path: { pageId } })) as Promise<Page>
}

/** Resolves the data blocks of a page; without `blocks`, all of them. */
export function postPageData(
  pageId: string,
  body: {
    variables: Record<string, unknown>
    blocks?: string[]
    cursors?: Record<string, string>
    /** Answers for this document instead of the saved one; only for people who may edit. */
    document?: PageDocument
  },
): Promise<PageData> {
  return unwrap(requestPageData({ path: { pageId }, body }))
}
