// The page endpoints, typed by hand to match internal/pages/page.go and the
// page data endpoint. This is the one place that knows their paths, so it can
// move to the generated client without touching a caller.
import { unwrap } from './errors'
import { client } from './generated/client.gen'

export interface PageVariable {
  name: string
  type: 'text' | 'number' | 'checkbox' | 'date' | 'dateRange' | 'select' | 'person' | 'record'
  fieldId?: string
  tableId?: string
  default?: unknown
}

export interface PageBlock {
  id: string
  type: string
  x: number
  y: number
  w: number
  h: number
  props: Record<string, unknown>
}

export interface PageDocument {
  version: number
  variables?: PageVariable[] | null
  blocks: PageBlock[]
}

export interface PageProblem {
  blockId?: string
  path?: string
  code: string
  message: string
}

export interface Page {
  id: string
  baseId: string
  name: string
  icon: string
  position: number
  access: 'base' | 'roles' | 'draft'
  version: number
  document: PageDocument
  canEdit: boolean
  problems?: PageProblem[] | null
  createdBy?: string
  createdAt: string
  updatedAt: string
}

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
  return unwrap(
    client.get<{ 200: Page }>({ url: '/api/v1/pages/{pageId}', path: { pageId } }),
  ) as Promise<Page>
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
