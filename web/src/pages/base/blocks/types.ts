import type { BlockResult, PageBlock } from '../../../lib/api/pages'
import type { BlockProps, BlockType } from './schema.gen'

/** Values of page variables by name, the built-in me, today and now included. */
export type VariableValues = Readonly<Record<string, unknown>>

/** What every block component gets. */
export interface BlockComponentProps<T extends BlockType | string = string> {
  block: PageBlock
  props: T extends BlockType ? BlockProps[T] : Record<string, unknown>
  result: BlockResult | undefined
  variables: VariableValues
  /** Sets a declared variable; undefined unsets it. */
  setVariable: (name: string, value: unknown) => void
  /** Reads this block's data again. */
  refresh: () => void
  canEdit: boolean
}
