// The translation pipeline for the web catalogues (web/src/locales/*.ts).
//
//   node scripts/i18n.mjs export [locale ...] [--out DIR]
//       Writes one flat JSON file per locale ({ "key": "text" }) plus en.json,
//       the source. Keys a locale lacks are exported as "". Default DIR:
//       i18n-export/. Hand these to translators and any JSON-aware tool.
//
//   node scripts/i18n.mjs import <locale> <file.json>
//       Rewrites web/src/locales/<locale>.ts from a JSON file. Empty or missing
//       entries keep the English text and are marked "// TODO translate" so the
//       file still type-checks and the parity report can count them. A new
//       locale is a new file; the script prints the one line for index.ts.
//
//   node scripts/i18n.mjs check
//       The parity report, per locale: keys missing, keys that no longer exist
//       in English (unused), placeholders that differ, entries still marked
//       TODO, and a registry check (every file is registered and vice versa).
//       Exits 1 on anything but TODO entries, so CI catches a drifted locale.
//
// Needs Node 24+, which reads the .ts catalogues directly.
import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = join(root, 'web/src/locales')
const SOURCE = 'en'
const TODO = '// TODO translate'

/** The locales registered in locales/index.ts. */
function registered() {
  const index = readFileSync(join(dir, 'index.ts'), 'utf8')
  const block = /localeLoaders = \{([\s\S]*?)\} as const/.exec(index)?.[1] ?? ''
  return [...block.matchAll(/^\s*([a-z]{2,3}(?:-[A-Za-z0-9]+)?|'[^']+'):/gm)].map((m) =>
    m[1].replaceAll("'", ''),
  )
}

/** The locale files on disk (everything but the registry itself). */
function onDisk() {
  return readdirSync(dir)
    .filter((f) => f.endsWith('.ts') && f !== 'index.ts')
    .map((f) => f.slice(0, -3))
}

async function load(locale) {
  const module = await import(pathToFileURL(join(dir, `${locale}.ts`)).href)
  const messages =
    module[locale.replace(/-(\w)/g, (_, c) => c.toUpperCase())] ?? Object.values(module)[0]
  if (!messages || typeof messages !== 'object')
    throw new Error(`${locale}.ts exports no catalogue`)
  return messages
}

/** Keys of lines marked TODO in a locale file. */
function todoKeys(locale) {
  const keys = new Set()
  const text = readFileSync(join(dir, `${locale}.ts`), 'utf8')
  for (const m of text.matchAll(/^\s+([A-Za-z0-9_]+):.*\/\/ TODO translate\s*$/gm)) keys.add(m[1])
  for (const m of text.matchAll(/^\s+([A-Za-z0-9_]+):\n\s+.*,\s*\/\/ TODO translate\s*$/gm))
    keys.add(m[1])
  return keys
}

const placeholders = (text) =>
  [...String(text).matchAll(/\{(\w+)\}/g)]
    .map((m) => m[1])
    .sort()
    .join(',')

function quote(value) {
  return `'${String(value).replaceAll('\\', '\\\\').replaceAll("'", "\\'").replaceAll('\n', '\\n')}'`
}

async function exportCommand(args) {
  const outIndex = args.indexOf('--out')
  const out = join(root, outIndex >= 0 ? args[outIndex + 1] : 'i18n-export')
  const wanted = args.filter((a, i) => !a.startsWith('--') && args[i - 1] !== '--out')
  const locales = wanted.length > 0 ? wanted : registered().filter((l) => l !== SOURCE)
  mkdirSync(out, { recursive: true })
  const source = await load(SOURCE)
  writeFileSync(join(out, `${SOURCE}.json`), `${JSON.stringify(source, null, 2)}\n`)
  for (const locale of locales) {
    const have = existsSync(join(dir, `${locale}.ts`)) ? await load(locale) : {}
    const todo = existsSync(join(dir, `${locale}.ts`)) ? todoKeys(locale) : new Set()
    const flat = {}
    for (const key of Object.keys(source)) flat[key] = todo.has(key) ? '' : (have[key] ?? '')
    writeFileSync(join(out, `${locale}.json`), `${JSON.stringify(flat, null, 2)}\n`)
    const empty = Object.values(flat).filter((v) => v === '').length
    console.log(
      `${locale}: ${Object.keys(flat).length - empty} translated, ${empty} to translate -> ${join(out, `${locale}.json`)}`,
    )
  }
}

async function importCommand([locale, file]) {
  if (!locale || !file) throw new Error('usage: import <locale> <file.json>')
  if (!/^[a-z]{2,3}(-[A-Za-z0-9]+)?$/.test(locale))
    throw new Error(`"${locale}" is not a language tag`)
  if (locale === SOURCE) throw new Error('English is the source; edit web/src/locales/en.ts')
  const incoming = JSON.parse(readFileSync(file, 'utf8'))
  const source = await load(SOURCE)
  const unknown = Object.keys(incoming).filter((k) => !(k in source))
  const lines = []
  let todo = 0
  const problems = []
  for (const [key, english] of Object.entries(source)) {
    const value = incoming[key]
    if (typeof value === 'string' && value.trim() !== '') {
      if (placeholders(value) !== placeholders(english)) {
        problems.push(
          `${key}: placeholders {${placeholders(value)}} differ from English {${placeholders(english)}}`,
        )
      }
      lines.push(`  ${key}: ${quote(value)},`)
    } else {
      todo++
      lines.push(`  ${key}: ${quote(english)}, ${TODO}`)
    }
  }
  const name = locale.replace(/-(\w)/g, (_, c) => c.toUpperCase())
  const target = join(dir, `${locale}.ts`)
  const isNew = !existsSync(target)
  writeFileSync(
    target,
    `import type { Messages } from './en'\n\nexport const ${name}: Messages = {\n${lines.join('\n')}\n}\n`,
  )
  spawnSync('pnpm', ['exec', 'biome', 'format', '--write', target], { cwd: root, stdio: 'ignore' })
  console.log(`${locale}: wrote ${target} (${lines.length - todo} translated, ${todo} marked TODO)`)
  for (const k of unknown) console.warn(`  ignored unknown key ${k}`)
  for (const p of problems) console.warn(`  warning: ${p}`)
  if (isNew || !registered().includes(locale)) {
    console.log(`Register it in web/src/locales/index.ts:`)
    console.log(
      `  localeLoaders: ${locale}: async (): Promise<Messages> => (await import('./${locale}')).${name},`,
    )
    console.log(`  localeNames:   ${locale}: '<native name>',`)
  }
  if (problems.length > 0) process.exitCode = 1
}

async function checkCommand() {
  const source = await load(SOURCE)
  const sourceKeys = Object.keys(source)
  let failed = false

  const reg = registered()
  const files = onDisk()
  for (const l of files.filter((f) => !reg.includes(f))) {
    console.log(`registry: locales/${l}.ts is not registered in locales/index.ts`)
    failed = true
  }
  for (const l of reg.filter((r) => !files.includes(r))) {
    console.log(`registry: ${l} is registered but locales/${l}.ts does not exist`)
    failed = true
  }

  for (const locale of files.filter((f) => f !== SOURCE)) {
    const have = await load(locale)
    const todo = todoKeys(locale)
    const missing = sourceKeys.filter((k) => !(k in have))
    const unused = Object.keys(have).filter((k) => !(k in source))
    const mismatched = sourceKeys.filter(
      (k) => k in have && !todo.has(k) && placeholders(have[k]) !== placeholders(source[k]),
    )
    const empty = sourceKeys.filter((k) => k in have && String(have[k]).trim() === '')
    const done = sourceKeys.length - missing.length - todo.size - empty.length
    console.log(
      `${locale}: ${done}/${sourceKeys.length} translated (${Math.round((100 * done) / sourceKeys.length)}%), ` +
        `${missing.length} missing, ${unused.length} unused, ${mismatched.length} placeholder mismatches, ` +
        `${todo.size} marked TODO, ${empty.length} empty`,
    )
    for (const [label, list] of [
      ['missing', missing],
      ['unused', unused],
      ['placeholder mismatch', mismatched],
      ['empty', empty],
    ]) {
      for (const key of list.slice(0, 50)) console.log(`  ${label}: ${key}`)
      if (list.length > 50) console.log(`  ... and ${list.length - 50} more ${label}`)
      if (list.length > 0) failed = true
    }
  }
  if (failed) {
    console.log('\ni18n parity check failed. Fix the locales above (docs/TRANSLATING.md).')
    process.exit(1)
  }
  console.log('i18n parity: every locale has exactly the keys of English.')
}

const [command, ...args] = process.argv.slice(2)
try {
  if (command === 'export') await exportCommand(args)
  else if (command === 'import') await importCommand(args)
  else if (command === 'check') await checkCommand()
  else {
    console.error('usage: node scripts/i18n.mjs export|import|check')
    process.exit(2)
  }
} catch (error) {
  console.error(error instanceof Error ? error.message : error)
  process.exit(1)
}
