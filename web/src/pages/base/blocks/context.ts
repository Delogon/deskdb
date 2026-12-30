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
  /** Variables whose value is from the address and was not picked by the person. */
  unpicked?: ReadonlySet<string>
  /** Variables whose value the server did not use. */
  ignored?: readonly string[] | null
  /** The answer is for other values than the page has now. */
  stale?: boolean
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
