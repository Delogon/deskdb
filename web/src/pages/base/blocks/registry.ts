// The web components of the page blocks, one file per block type.
//
// To add a data block (say `list`): add the Go file in internal/pages/blocks,
// run `make gen-api`, and add `list.tsx` to this folder. Nothing else needs to
// be edited. The file name is the block type, and each block is its own chunk.
//
//   import type { BlockComponentProps } from './types'
//
//   /** The host shows loading, errors and "not available" until there is a result. */
//   export const hasData = true
//
//   export default function ListBlock({ block, props, result, variables,
//     setVariable, refresh, canEdit }: BlockComponentProps<'list'>) { ... }
//
// - `props` are the block's properties (BlockProps['list'] of schema.gen.ts).
// - `result` is this block's entry of POST /pages/{id}/data, always `ok`.
// - `variables` has me, today, now and every declared variable that is set.
//   `setVariable(name, undefined)` unsets one.
// - `refresh()` reads this block's data again, for example after a write. A
//   change to a table named by a `tableId` or `viewId` in the props, or by a
//   name that ends in one (or a `tableId` in the result), already does so.
// - `useBlockPage()` (context.ts) has the base and page ids.
// - A block scrolls inside its h rows. `export const grows = true` makes it
//   grow with its content instead, as text does.
import {
  type ComponentType,
  createElement,
  type LazyExoticComponent,
  lazy,
  type ReactNode,
} from 'react'
import { ScrollBody } from '../ScrollBody'
import type { BlockComponentProps } from './types'

interface BlockModule {
  // biome-ignore lint/suspicious/noExplicitAny: every block names its own props type
  default: ComponentType<BlockComponentProps<any>>
  grows?: boolean
  hasData?: boolean
}

const modules = import.meta.glob<BlockModule>(['./*.tsx', '!./*.test.tsx'])

export type HostedBlockProps = BlockComponentProps & {
  /** Shown by a data block while it has no result: loading, or what failed. */
  pending: ReactNode
}

const cache = new Map<string, LazyExoticComponent<ComponentType<HostedBlockProps>>>()

/** The component of a block type, or undefined when this app has none. */
export function blockComponent(type: string) {
  const load = modules[`./${type}.tsx`]
  if (!load) return undefined
  let component = cache.get(type)
  if (!component) {
    component = lazy(async () => {
      const module = await load()
      // biome-ignore lint/correctness/noComponentHookFactories: made once per block type and cached
      function Hosted({ pending, ...props }: HostedBlockProps) {
        if (module.hasData && !props.result) return pending
        const element = createElement(module.default, props)
        return module.grows ? element : createElement(ScrollBody, null, element)
      }
      return { default: Hosted }
    })
    cache.set(type, component)
  }
  return component
}

/** Forgets a component that failed to load, so that trying again loads it again. */
export function forgetBlockComponent(type: string) {
  cache.delete(type)
}
