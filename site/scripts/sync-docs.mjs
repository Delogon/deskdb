// Copies docs/**/*.md into src/content/docs with generated frontmatter, so the
// site is built from the same files GitHub shows. docs/ is never changed.
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { dirname, join, posix, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BASE, REPO, slugForDocPath } from './docs-map.mjs'

const siteDir = fileURLToPath(new URL('..', import.meta.url))
const docsDir = join(siteDir, '..', 'docs')
const outDir = join(siteDir, 'src', 'content', 'docs')

function walk(dir) {
  const files = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) files.push(...walk(full))
    else files.push(full)
  }
  return files.sort()
}

// plain turns a little inline Markdown into text for a title or description.
function plain(text) {
  return text
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\[[^\]]*\]/g, '$1')
    .replace(/[`*_]+/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

// splitTitle returns the first top-level heading and the body without it.
function splitTitle(text) {
  const lines = text.split('\n')
  let fence = false
  for (let i = 0; i < lines.length; i++) {
    if (/^\s*(```|~~~)/.test(lines[i])) fence = !fence
    if (!fence && /^# /.test(lines[i])) {
      const title = plain(lines[i].slice(2))
      lines.splice(i, 1)
      return { title, body: lines.join('\n').replace(/^\s*\n/, '') }
    }
  }
  return { title: null, body: text }
}

// firstParagraph is the first run of prose lines, as a short plain sentence.
function firstParagraph(body) {
  const lines = body.split('\n')
  let fence = false
  let para = []
  for (const line of lines) {
    if (/^\s*(```|~~~)/.test(line)) {
      fence = !fence
      continue
    }
    if (fence) continue
    if (line.trim() === '') {
      if (para.length) break
      continue
    }
    if (/^(#|\||[-*+] |\d+[.)] |>|<|\[[^\]]+\]:|!\[)/.test(line)) {
      if (para.length) break
      // Not prose: skip this block.
      para = []
      continue
    }
    para.push(line.trim())
  }
  const text = plain(para.join(' '))
  if (!text) return null
  // Whole sentences, until there is enough to say what the page is about.
  let chosen = ''
  for (const sentence of text.match(/.*?[.!?](\s|$)|.+$/g) ?? [text]) {
    if (chosen && chosen.length + sentence.length > 180) break
    chosen = `${chosen} ${sentence}`.trim()
    if (chosen.length >= 60) break
  }
  if (chosen.length <= 180) return chosen
  return `${chosen.slice(0, 177).replace(/\s+\S*$/, '')}...`
}

// The guide pages follow the order of docs/README.md, "I use DeskDB".
function guideOrder(readme) {
  const section = readme.split(/^## /m).find((s) => s.startsWith('I use DeskDB')) ?? ''
  const order = new Map()
  for (const m of section.matchAll(/\]\((guide\/[^)#]+\.md)/g)) {
    if (!order.has(m[1])) order.set(m[1], order.size + 1)
  }
  return order
}

const q = (s) => JSON.stringify(s)

const homeHero = `template: splash
hero:
  title: DeskDB
  tagline: An open-source database with a spreadsheet-style grid. One small program plus PostgreSQL, built so people and AI agents can work in the same tables.
  image:
    light: ../../assets/logo.svg
    dark: ../../assets/logo-dark.svg
    alt: The DeskDB logo
  actions:
    - text: Getting started
      link: ${BASE}/guide/getting-started/
      icon: right-arrow
    - text: Install
      link: ${BASE}/reference/install/
      variant: minimal
`

rmSync(outDir, { recursive: true, force: true })
mkdirSync(outDir, { recursive: true })

const readme = readFileSync(join(docsDir, 'README.md'), 'utf8')
const order = guideOrder(readme)
const seen = new Map()
let count = 0

for (const file of walk(docsDir)) {
  const rel = relative(docsDir, file).split('\\').join('/')
  if (rel.startsWith('assets/') || !rel.endsWith('.md')) continue
  const slug = slugForDocPath(rel)
  if (seen.has(slug)) throw new Error(`${rel} and ${seen.get(slug)} both map to ${slug}`)
  seen.set(slug, rel)

  const raw = readFileSync(file, 'utf8').replace(/\r\n/g, '\n')
  let { title, body } = splitTitle(raw)
  // The release notes have no heading: the file name is the version.
  if (!title) title = `DeskDB ${posix.basename(rel, '.md')}`
  const isIndex = slug === 'index'
  if (isIndex) {
    // The link to this site is for readers on GitHub.
    body = body.replace(/^Read these docs as a website:.*\n+/m, '')
  }
  const description = firstParagraph(body)

  const fm = [`title: ${q(title)}`]
  if (description) fm.push(`description: ${q(description)}`)
  fm.push(`editUrl: ${q(`${REPO}/edit/main/docs/${rel}`)}`)
  fm.push(`sourcePath: ${q(rel)}`)
  if (isIndex) fm.push(homeHero.trimEnd())
  else if (slug.endsWith('/index')) fm.push('sidebar:\n  label: Overview\n  order: 0')
  else if (order.has(rel)) fm.push(`sidebar:\n  order: ${order.get(rel)}`)

  const out = join(outDir, `${slug}.md`)
  mkdirSync(dirname(out), { recursive: true })
  writeFileSync(out, `---\n${fm.join('\n')}\n---\n\n${body.trimEnd()}\n`)
  count++
}

// Images, and the logo and favicon the config and the home page use.
const assets = join(docsDir, 'assets')
let assetCount = 0
if (existsSync(assets)) {
  for (const file of walk(assets)) {
    const target = join(siteDir, 'public', 'assets', relative(assets, file))
    mkdirSync(dirname(target), { recursive: true })
    copyFileSync(file, target)
    assetCount++
  }
  mkdirSync(join(siteDir, 'src', 'assets'), { recursive: true })
  for (const logo of ['logo.svg', 'logo-dark.svg']) {
    copyFileSync(join(assets, logo), join(siteDir, 'src', 'assets', logo))
  }
  copyFileSync(join(assets, 'icon.svg'), join(siteDir, 'public', 'favicon.svg'))
}

console.log(`sync-docs: ${count} pages and ${assetCount} assets copied from docs/`)
