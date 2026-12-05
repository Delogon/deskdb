// Finds user-visible text in the web app's JSX that does not come from a
// message catalogue: text between tags, string literals in text position, and
// the attributes a screen reader or a tooltip shows (aria-label, title,
// placeholder, alt, ...). It fails when it finds any that is not on the
// allow-list (scripts/i18n-allowlist.json), so a new English string in a
// component cannot slip past the translation work.
//
//   node scripts/check-i18n-literals.mjs          check, exit 1 on findings
//   node scripts/check-i18n-literals.mjs --list   print findings as allow-list entries
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
// TypeScript 7 (the native compiler) has no JavaScript API; the parser comes from Microsoft's
// side-by-side TypeScript 6 package.
import ts from '@typescript/typescript6'

const root = fileURLToPath(new URL('..', import.meta.url))
const source = join(root, 'web/src')
const allowlistPath = join(root, 'scripts/i18n-allowlist.json')

// Attributes whose value a person reads or hears.
const textAttributes = new Set([
  'aria-label',
  'aria-description',
  'aria-placeholder',
  'aria-roledescription',
  'aria-valuetext',
  'title',
  'placeholder',
  'alt',
  'label',
])

// Property names (object keys and destructuring defaults) that carry text a
// person reads: { label: 'Hide in view' }, ariaLabel = 'Rich text editor'.
const textProperties = new Set([
  'label',
  'title',
  'ariaLabel',
  'placeholder',
  'description',
  'message',
  'hint',
  'tooltip',
  'saveLabel',
  'cancelLabel',
])

const skipDirs = new Set(['generated', 'test', 'locales'])

function* walk(dir) {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) {
      if (!skipDirs.has(name)) yield* walk(path)
    } else if (/\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name) && !name.endsWith('.d.ts')) {
      yield path
    }
  }
}

// A literal is text a person would read when it has a letter in it. Symbols,
// digits and punctuation alone (a separator, an arrow) are not translated.
// A lower-case identifier (viewGrid, a11yKeyMove) is a catalogue key, not text.
const hasLetter = (text) => /\p{L}/u.test(text) && !/^[a-z][A-Za-z0-9]*$/.test(text)

export function findLiterals(fileName, text) {
  const file = ts.createSourceFile(
    fileName,
    text,
    ts.ScriptTarget.Latest,
    true,
    fileName.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  )
  const found = []
  const report = (node, value) => {
    const { line } = file.getLineAndCharacterOfPosition(node.getStart(file))
    found.push({ line: line + 1, text: value.replace(/\s+/g, ' ').trim() })
  }
  const visit = (node) => {
    if (ts.isJsxText(node)) {
      if (hasLetter(node.text)) report(node, node.text)
    } else if (ts.isJsxAttribute(node) && textAttributes.has(node.name.getText(file))) {
      const init = node.initializer
      if (init && ts.isStringLiteral(init) && hasLetter(init.text)) report(init, init.text)
      if (
        init &&
        ts.isJsxExpression(init) &&
        init.expression &&
        (ts.isStringLiteral(init.expression) ||
          ts.isNoSubstitutionTemplateLiteral(init.expression)) &&
        hasLetter(init.expression.text)
      ) {
        report(init.expression, init.expression.text)
      }
    } else if (
      ts.isJsxExpression(node) &&
      node.expression &&
      (ts.isJsxElement(node.parent) || ts.isJsxFragment(node.parent)) &&
      (ts.isStringLiteral(node.expression) ||
        ts.isNoSubstitutionTemplateLiteral(node.expression)) &&
      hasLetter(node.expression.text)
    ) {
      report(node.expression, node.expression.text)
    }
    if (
      (ts.isPropertyAssignment(node) || ts.isBindingElement(node) || ts.isParameter(node)) &&
      node.name &&
      (ts.isIdentifier(node.name) || ts.isStringLiteral(node.name)) &&
      textProperties.has(node.name.text)
    ) {
      const value = ts.isPropertyAssignment(node) ? node.initializer : node.initializer
      if (
        value &&
        (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value)) &&
        hasLetter(value.text)
      ) {
        report(value, value.text)
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return found
}

function loadAllowlist() {
  try {
    return JSON.parse(readFileSync(allowlistPath, 'utf8'))
  } catch {
    return []
  }
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const allowed = loadAllowlist()
  const used = new Set()
  const findings = []
  for (const path of walk(source)) {
    const rel = relative(root, path)
    for (const hit of findLiterals(path, readFileSync(path, 'utf8'))) {
      const index = allowed.findIndex(
        (entry) => entry.text === hit.text && (entry.file === rel || entry.file === '*'),
      )
      if (index >= 0) used.add(index)
      else findings.push({ file: rel, ...hit })
    }
  }

  if (process.argv.includes('--list')) {
    const entries = findings.map(({ file, text }) => ({ file, text, reason: '' }))
    console.log(JSON.stringify(entries, null, 2))
    process.exit(0)
  }

  const stale = allowed.filter((_, i) => !used.has(i))
  for (const f of findings) {
    console.error(`${f.file}:${f.line}: untranslated text "${f.text}"`)
  }
  for (const entry of stale) {
    console.error(`scripts/i18n-allowlist.json: unused entry for "${entry.text}" in ${entry.file}`)
  }
  if (findings.length > 0 || stale.length > 0) {
    console.error(
      `\n${findings.length} untranslated literal(s). Move the text into web/src/locales/en.ts and de.ts ` +
        'and use t.<key>; or, for a brand name or a code sample, add it to scripts/i18n-allowlist.json with a reason.',
    )
    process.exit(1)
  }
  console.log('i18n literals: every visible string in the JSX comes from a catalogue.')
}
