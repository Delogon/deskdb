import { readdirSync, readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const dist = new URL('../web/dist/', import.meta.url)
const manifest = JSON.parse(readFileSync(new URL('.vite/manifest.json', dist), 'utf8'))
const budget = 350 * 1024
const pages = Object.entries(manifest).filter(
  ([id, chunk]) => id.startsWith('src/pages/') && chunk.isDynamicEntry,
)

if (!manifest['index.html']?.isEntry || pages.length === 0) {
  throw new Error('Expected the HTML entry and lazy route pages in the Vite manifest')
}

const sizes = new Map()
function gzipBytes(files) {
  let total = 0
  for (const file of files) {
    if (!sizes.has(file)) {
      sizes.set(file, gzipSync(readFileSync(new URL(file, dist))).length)
    }
    total += sizes.get(file)
  }
  return total
}

function addStaticAssets(id, files) {
  const chunk = manifest[id]
  if (files.has(chunk.file)) return

  files.add(chunk.file)
  for (const asset of [...(chunk.css ?? []), ...(chunk.assets ?? [])]) files.add(asset)
  for (const imported of chunk.imports ?? []) addStaticAssets(imported, files)
}

const initial = new Set(['index.html'])
addStaticAssets('index.html', initial)

// Route pages load at navigation. Nested dynamic imports, such as the rich-text
// editor, load only when needed. Shared static assets count once per route.
for (const [page] of pages) {
  const assets = new Set(initial)
  addStaticAssets(page, assets)
  const bytes = gzipBytes(assets)
  console.log(`${page}: ${bytes} gzipped bytes (budget: ${budget})`)
  if (bytes > budget) process.exitCode = 1
}

const shipped = readdirSync(new URL('assets/', dist)).map((file) => `assets/${file}`)
console.log(`All shipped web assets: ${gzipBytes(['index.html', ...shipped])} gzipped bytes`)
