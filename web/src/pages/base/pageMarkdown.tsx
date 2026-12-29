// The Markdown subset of text blocks: paragraphs, lists, *emphasis*, **bold**
// and links. It builds React elements and never HTML, so nothing in the text
// can become markup, and it knows no images.
import { useRouter } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { focusRing } from '../../components/ui'

/**
 * The address of a link, if it is one a page may carry: http(s), or a path in
 * this app. `javascript:`, `data:` and `//other.host` are not.
 */
export function safeHref(url: string | undefined): { href: string; external: boolean } | undefined {
  if (!url) return undefined
  // Browsers drop tabs and newlines and read a backslash as a slash, so an
  // address with any of them may not be what it looks like.
  // biome-ignore lint/suspicious/noControlCharactersInRegex: they are what is refused
  if (/[\u0000-\u0020\\]/.test(url)) return undefined
  if (url.startsWith('/')) {
    return url.startsWith('//') ? undefined : { href: url, external: false }
  }
  if (!/^https?:\/\//i.test(url)) return undefined
  try {
    const parsed = new URL(url)
    return parsed.username || parsed.password ? undefined : { href: parsed.href, external: true }
  } catch {
    return undefined
  }
}

function MarkdownLink({ url, children }: { url: string; children: ReactNode }) {
  const router = useRouter({ warn: false })
  const target = safeHref(url)
  if (!target) return <>{children}</>
  const className = `rounded text-[var(--db-accent)] underline ${focusRing}`
  if (target.external) {
    return (
      <a href={target.href} target="_blank" rel="noopener noreferrer" className={className}>
        {children}
      </a>
    )
  }
  return (
    <a
      href={target.href}
      className={className}
      onClick={(event) => {
        if (event.button || event.metaKey || event.ctrlKey || event.shiftKey || !router) return
        event.preventDefault()
        router.history.push(target.href)
      }}
    >
      {children}
    </a>
  )
}

// One inline construct: an escaped character, an image (only its text is
// kept), a link, bold, or emphasis. Every part is bounded, so that no text
// makes matching slow.
const inline =
  /\\([\\`*_[\]()#+\-.!<>])|!\[([^\]\n]{0,500})\]\([^)\n]{0,2000}\)|\[([^\]\n]{1,500})\]\(([^()\s]{0,2000}(?:\([^()\s]{0,500}\)[^()\s]{0,500})?)\)|\*\*(\S(?:[^*]{0,2000}?\S)?)\*\*|__(\S(?:[^_]{0,2000}?\S)?)__|\*([^\s*](?:[^*]{0,2000}?[^\s*])?)\*|(?<![\p{L}\p{N}])_([^\s_](?:[^_]{0,2000}?[^\s_])?)_(?![\p{L}\p{N}])/gu

function renderInline(text: string, depth = 0): ReactNode[] {
  if (depth > 3) return [text]
  const out: ReactNode[] = []
  let done = 0
  for (const match of text.matchAll(inline)) {
    const [whole, escaped, imageText, linkText, url, bold, bold2, em, em2] = match
    out.push(text.slice(done, match.index))
    done = match.index + whole.length
    const key = match.index
    if (escaped !== undefined) out.push(escaped)
    else if (imageText !== undefined) out.push(imageText)
    else if (linkText !== undefined) {
      out.push(
        <MarkdownLink key={key} url={url ?? ''}>
          {renderInline(linkText, depth + 1)}
        </MarkdownLink>,
      )
    } else if (bold !== undefined || bold2 !== undefined) {
      out.push(<strong key={key}>{renderInline(bold ?? bold2 ?? '', depth + 1)}</strong>)
    } else out.push(<em key={key}>{renderInline(em ?? em2 ?? '', depth + 1)}</em>)
  }
  out.push(text.slice(done))
  return out
}

const bullet = /^\s{0,3}[-*+]\s+(.*)$/
const numbered = /^\s{0,3}(\d{1,9})[.)]\s+(.*)$/

export function Markdown({ source }: { source: string }) {
  const blocks: ReactNode[] = []
  let paragraph: string[] = []
  let list: { ordered: boolean; start: number; items: string[] } | undefined
  const flush = () => {
    const key = blocks.length
    if (paragraph.length) {
      blocks.push(<p key={key}>{renderInline(paragraph.join('\n'))}</p>)
      paragraph = []
    }
    if (list) {
      const items = list.items.map((item, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: lines of one text never reorder
        <li key={index}>{renderInline(item)}</li>
      ))
      blocks.push(
        list.ordered ? (
          <ol key={key} start={list.start} className="list-decimal pl-5">
            {items}
          </ol>
        ) : (
          <ul key={key} className="list-disc pl-5">
            {items}
          </ul>
        ),
      )
      list = undefined
    }
  }
  for (const line of (source ?? '').split(/\r?\n/)) {
    const unordered = bullet.exec(line)
    const ordered = unordered ? null : numbered.exec(line)
    if (!line.trim()) {
      flush()
    } else if (unordered || ordered) {
      if (paragraph.length || (list && list.ordered !== Boolean(ordered))) flush()
      list ??= { ordered: Boolean(ordered), start: Number(ordered?.[1] ?? 1), items: [] }
      list.items.push(unordered?.[1] ?? ordered?.[2] ?? '')
    } else if (list) {
      // An indented or lazy line continues the item above it.
      list.items[list.items.length - 1] += `\n${line.trim()}`
    } else {
      paragraph.push(line)
    }
  }
  flush()
  return <div className="space-y-2 break-words text-sm leading-6">{blocks}</div>
}
