import { createContext, useContext } from 'react'

export interface BlockPage {
  baseId: string
  pageId: string
  /** What to take from a heading's level: 1 when the page has no level 1. */
  headingOffset: number
}

export const BlockPageContext = createContext<BlockPage>({
  baseId: '',
  pageId: '',
  headingOffset: 0,
})

/** The base and page a block is on. */
export function useBlockPage(): BlockPage {
  return useContext(BlockPageContext)
}
