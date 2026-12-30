import type { BlockResult, PageBlock } from '../../../lib/api/pages'
import type { BlockProps, BlockType } from './schema.gen'

/** Values of page variables by name, the built-in me, today and now included. */
export type VariableValues = Readonly<Record<string, unknown>>

/** What every block component gets. */
export interface BlockComponentProps<T extends BlockType | string = string> {
  block: PageBlock
  /** The name of the block's landmark, unique on the page. */
  name?: string
  props: T extends BlockType ? BlockProps[T] : Record<string, unknown>
  result: BlockResult | undefined
  variables: VariableValues
  /**
   * Sets a declared variable; undefined unsets it. A value copied from one that
   * the person did not pick (BlockPage.unpicked) does not count as picked.
   * While somebody is typing, the value replaces the last step of the history.
   */
  setVariable: (name: string, value: unknown, copied?: boolean, typing?: boolean) => void
  /** Reads this block's data again. */
  refresh: () => void
  canEdit: boolean
}
