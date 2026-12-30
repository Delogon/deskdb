import { useBlockPage } from './context'
import type { BlockComponentProps } from './types'

export const grows = true

const size = {
  1: 'text-2xl font-semibold tracking-tight',
  2: 'text-lg font-semibold',
  3: 'text-sm font-semibold',
} as const

export default function HeadingBlock({ props }: BlockComponentProps<'heading'>) {
  const { headingOffset } = useBlockPage()
  const level = props.level === 1 || props.level === 3 ? props.level : 2
  // The page's name is the h1.
  const Tag = `h${Math.max(2, level + 1 - headingOffset)}` as 'h2' | 'h3' | 'h4'
  return (
    <Tag className={`flex min-h-12 items-end break-words pb-1 ${size[level]}`}>{props.text}</Tag>
  )
}
