// Rewrites the relative links of docs/ to the pages of the site.
//
// The pages are written for GitHub, where a link such as ../API.md#versioning
// is relative to the file's own place in docs/. The sync script keeps that
// place in the frontmatter (sourcePath), so the link is resolved against it
// and mapped to the page, or to the file on GitHub when it is not a docs page.
import { existsSync, statSync } from 'node:fs'
import { posix, resolve } from 'node:path'
import { githubUrl, pagePath, SITE_ORIGIN, slugForDocPath } from '../scripts/docs-map.mjs'

// Astro runs from site/ (also when the page endpoint is bundled, which moves
// this file), so the repository is its parent.
const repoDir = `${resolve(process.cwd(), '..')}/`
const docsDir = `${repoDir}docs/`

// rewriteHref returns the new URL, or null when the link is left alone. With
// absolute set, a site page gets its full address (for the Markdown copies).
export function rewriteHref(href, sourcePath, { absolute = false } = {}) {
  if (!href || href.startsWith('#') || href.startsWith('/')) return null
  if (/^[a-z][a-z0-9+.-]*:/i.test(href)) return null
  const hashAt = href.search(/[?#]/)
  const target = decodeURIComponent(hashAt < 0 ? href : href.slice(0, hashAt))
  const suffix = hashAt < 0 ? '' : href.slice(hashAt)
  // The path of the target in the repository.
  const repoPath = posix.normalize(posix.join('docs', posix.dirname(sourcePath), target))
  if (repoPath.startsWith('../')) return null
  const inDocs = repoPath.startsWith('docs/')
  const docPath = repoPath.slice('docs/'.length)
  const origin = absolute ? SITE_ORIGIN : ''

  let page = null
  if (inDocs && /\.md$/i.test(docPath) && existsSync(`${docsDir}${docPath}`)) {
    page = docPath
  } else if (inDocs && existsSync(`${docsDir}${docPath}README.md`) && /\/$|^$/.test(docPath)) {
    page = `${docPath}README.md`
  }
  if (page) return `${origin}${pagePath(slugForDocPath(page))}${suffix.replace(/^\?[^#]*/, '')}`

  // Assets that docs/ owns are copied to /assets by the sync script.
  if (inDocs && docPath.startsWith('assets/') && existsSync(`${docsDir}${docPath}`)) {
    return `${origin}${pagePath('assets').replace(/assets\/$/, '')}${docPath}${suffix}`
  }

  // Anything else in the repository is shown on GitHub.
  const abs = `${repoDir}${repoPath}`
  const kind = existsSync(abs) && statSync(abs).isDirectory() ? 'tree' : 'blob'
  return `${githubUrl(repoPath.replace(/\/$/, ''), kind)}${suffix}`
}

// The plugin for Astro's Markdown processor (Sätteri). It works on the mdast
// tree, like a remark plugin: link, image and definition nodes, never the raw
// text. The path of the page in docs/ comes from its frontmatter.
export default function docsLinks() {
  const fix = (node, ctx) => {
    const sourcePath = ctx.data?.astro?.frontmatter?.sourcePath
    if (!sourcePath) return
    const next = rewriteHref(node.url, sourcePath)
    if (next) ctx.setProperty(node, 'url', next)
  }
  return { name: 'deskdb-docs-links', link: fix, image: fix, definition: fix }
}
