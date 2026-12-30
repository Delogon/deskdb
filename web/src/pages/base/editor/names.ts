import type { PageBlock } from '../../../lib/api/pages'
import type { PageMessages } from '../../../locales/pages'
import { blockNames } from '../PageBody'

/**
 * The name of every block in the editor. Blocks of the same name are numbered
 * in the order of their ids, so that a name stays while a block is moved.
 */
export function namesById(
  blocks: readonly PageBlock[],
  text: PageMessages,
): ReadonlyMap<string, string> {
  const order = [...blocks].sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true }))
  const names = blockNames(order, text)
  return new Map(order.map((block, index) => [block.id, names[index] ?? block.id]))
}
