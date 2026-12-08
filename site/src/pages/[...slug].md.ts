import { getCollection } from 'astro:content'
import type { APIRoute, GetStaticPaths } from 'astro'
import { rewriteHref } from '../remark-docs-links.mjs'

// Every page as plain Markdown at <page>.md, for agents and for "View as
// Markdown". The links are resolved to full addresses.
export const getStaticPaths = (async () => {
  const pages = await getCollection('docs')
  return pages.map((entry) => ({ params: { slug: entry.id }, props: { entry } }))
}) satisfies GetStaticPaths

// Inline links, images and reference definitions outside code fences.
function resolveLinks(body: string, sourcePath: string): string {
  const fix = (url: string) => rewriteHref(url, sourcePath, { absolute: true }) ?? url
  let fence = false
  return body
    .split('\n')
    .map((line) => {
      if (/^\s*(```|~~~)/.test(line)) fence = !fence
      if (fence) return line
      return line
        .replace(/(\]\()([^)\s]+)/g, (_m, open: string, url: string) => open + fix(url))
        .replace(
          /^(\s{0,3}\[[^\]]+\]:\s*)(\S+)/,
          (_m, open: string, url: string) => open + fix(url),
        )
    })
    .join('\n')
}

export const GET: APIRoute = ({ props }) => {
  const { entry } = props as { entry: Awaited<ReturnType<typeof getCollection<'docs'>>>[number] }
  const body = resolveLinks(entry.body ?? '', entry.data.sourcePath ?? 'README.md')
  return new Response(`# ${entry.data.title}\n\n${body.trim()}\n`, {
    headers: { 'Content-Type': 'text/markdown; charset=utf-8' },
  })
}
