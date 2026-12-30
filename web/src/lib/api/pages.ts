// The page endpoints. Reading a page goes through the generated client; the page
// data endpoint is still typed by hand here.
import { unwrap } from './errors'
import {
  type Page as GeneratedPage,
  type PageBlock as GeneratedPageBlock,
  type PageDocument as GeneratedPageDocument,
  getPage as requestPage,
} from './generated'
import { client } from './generated/client.gen'

export type { PageProblem, PageVariable } from './generated'

/** A block; its props are an object that the block's type describes. */
export type PageBlock = Omit<GeneratedPageBlock, 'props'> & { props: Record<string, unknown> }
export type PageDocument = Omit<GeneratedPageDocument, 'blocks'> & { blocks: PageBlock[] }
export type Page = Omit<GeneratedPage, 'document'> & { document: PageDocument }

/** What the server answers for one data block. The rest depends on the block. */
export interface BlockResult {
  ok: boolean
  code?: string
  [key: string]: unknown
}

export interface PageData {
  blocks: Record<string, BlockResult>
}

export const pageKeys = {
  page: (pageId: string) => ['page', pageId] as const,
  data: (pageId: string) => ['page-data', pageId] as const,
}

export function getPage(pageId: string): Promise<Page> {
  return unwrap(requestPage({ path: { pageId } })) as Promise<Page>
}

/** Resolves the data blocks of a page; without `blocks`, all of them. */
export function postPageData(
  pageId: string,
  body: { variables: Record<string, unknown>; blocks?: string[] },
): Promise<PageData> {
  return unwrap(
    client.post<{ 200: PageData }>({
      url: '/api/v1/pages/{pageId}/data',
      path: { pageId },
      body,
      headers: { 'Content-Type': 'application/json' },
    }),
  ) as Promise<PageData>
}
