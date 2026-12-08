// The one mapping from a path under docs/ to a page of the site. The sync
// script, the link rewriter and the link checker all use it, so a link and its
// target cannot disagree.
import { posix } from 'node:path'

export const SITE_ORIGIN = 'https://delogon.github.io'
export const BASE = '/deskdb'
export const REPO = 'https://github.com/Delogon/deskdb'

const clean = (name) => name.toLowerCase().replace(/[._\s]+/g, '-')

// slugForDocPath maps 'guide/README.md' to 'guide/index', 'README.md' to
// 'index' and 'ADMIN.md' to 'reference/admin'. The reference pages that sit at
// the top of docs/ live under reference/, so ADMIN.md (the admin panel) and
// admin/README.md (the admin guide) do not both claim /admin/.
export function slugForDocPath(docPath) {
  const parts = docPath.replace(/\.md$/i, '').split('/')
  const base = parts.pop()
  const dirs = parts.map(clean)
  if (base.toLowerCase() === 'readme') return [...dirs, 'index'].join('/')
  if (dirs.length === 0) return `reference/${clean(base)}`
  return [...dirs, clean(base)].join('/')
}

// pagePath is the URL path of a slug, with the base and a trailing slash.
export function pagePath(slug) {
  if (slug === 'index') return `${BASE}/`
  return `${BASE}/${slug.replace(/\/index$/, '')}/`
}

export function githubUrl(repoPath, kind = 'blob') {
  return `${REPO}/${kind}/main/${posix.normalize(repoPath)}`
}
