// Checks the built site: every internal link (href or src starting with the
// base path) must point at a file in dist/, and a #anchor at an id in it. Run it after `pnpm build`.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BASE } from './docs-map.mjs'

const dist = fileURLToPath(new URL('../dist/', import.meta.url))
if (!existsSync(dist)) {
  console.error('check-links: dist/ does not exist; run the build first')
  process.exit(1)
}

function* htmlFiles(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) yield* htmlFiles(full)
    else if (entry.name.endsWith('.html')) yield full
  }
}

// The ids in a page, for the anchors of links to it.
const idCache = new Map()
function idsOf(file) {
  if (!idCache.has(file)) {
    const ids = new Set()
    for (const m of readFileSync(file, 'utf8').matchAll(/\sid="([^"]+)"/g)) ids.add(m[1])
    idCache.set(file, ids)
  }
  return idCache.get(file)
}

function fileOf(urlPath) {
  const rel = decodeURIComponent(urlPath.slice(BASE.length)).replace(/^\//, '')
  const full = join(dist, rel)
  return existsSync(full) && statSync(full).isDirectory() ? join(full, 'index.html') : full
}

function exists(urlPath) {
  const rel = decodeURIComponent(urlPath.slice(BASE.length)).replace(/^\//, '')
  const full = join(dist, rel)
  if (!existsSync(full)) return false
  if (statSync(full).isDirectory()) return existsSync(join(full, 'index.html'))
  return true
}

let pages = 0
let links = 0
const broken = []
for (const file of htmlFiles(dist)) {
  pages++
  const html = readFileSync(file, 'utf8')
  for (const m of html.matchAll(/\s(?:href|src)="([^"]+)"/g)) {
    const url = m[1].replace(/&amp;/g, '&')
    if (url !== BASE && !url.startsWith(`${BASE}/`)) continue
    links++
    const path = url.split(/[?#]/)[0]
    const where = file.slice(dist.length)
    if (!exists(path)) {
      broken.push(`${where}: ${url}`)
      continue
    }
    // An anchor must name an id in an HTML target (not in a CSS or .md file).
    const anchor = url.includes('#') ? decodeURIComponent(url.split('#')[1]) : ''
    const target = fileOf(path)
    if (anchor && target.endsWith('.html') && !idsOf(target).has(anchor)) {
      broken.push(`${where}: ${url} (no such anchor)`)
    }
  }
}

console.log(`check-links: ${links} internal links in ${pages} pages`)
if (broken.length) {
  for (const b of broken) console.error(`broken: ${b}`)
  process.exit(1)
}
