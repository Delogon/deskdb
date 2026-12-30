import { createContext, useContext } from 'react'
import type { PageVariable } from '../../../lib/api/pages'

export interface BlockPage {
  baseId: string
  pageId: string
  /** What to take from a heading's level: 1 when the page has no level 1. */
  headingOffset: number
  /** The page's variable declarations. */
  declared: readonly PageVariable[]
  /** The set variables as chosen: a person may still be "me". */
  chosen: Readonly<Record<string, unknown>>
}

export const BlockPageContext = createContext<BlockPage>({
  baseId: '',
  pageId: '',
  headingOffset: 0,
  declared: [],
  chosen: {},
})

/** The base and page a block is on. */
export function useBlockPage(): BlockPage {
  return useContext(BlockPageContext)
}
