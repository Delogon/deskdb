// The component of a block whose code is in ./all, loaded when it is shown.
import { lazy } from 'react'
import type { BlockType } from '../blocks/schema.gen'
import type { BlockComponentProps } from '../blocks/types'

type Name = 'board' | 'gallery' | 'list' | 'record' | 'view'

export function lazyBlock<T extends Name & BlockType>(name: T) {
  const Block = lazy(async () => {
    const all = await import('./all')
    return { default: all[name] as React.ComponentType<BlockComponentProps<T>> }
  })
  // biome-ignore lint/correctness/noComponentHookFactories: called once per block type, at module level
  return function LazyBlock(props: BlockComponentProps<T>) {
    return <Block {...(props as React.ComponentProps<typeof Block>)} />
  }
}
