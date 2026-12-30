import { Markdown } from '../pageMarkdown'
import type { BlockComponentProps } from './types'

export const grows = true

export default function TextBlock({ props }: BlockComponentProps<'text'>) {
  return <Markdown source={props.markdown} />
}
